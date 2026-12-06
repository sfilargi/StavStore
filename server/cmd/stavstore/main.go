// Command stavstore is the StavStore catalog server and CLI.
package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"

	"stavstore/server/internal/apk"
	"stavstore/server/internal/config"
	"stavstore/server/internal/index"
	"stavstore/server/internal/obtainium"
	"stavstore/server/internal/poller"
	"stavstore/server/internal/push"
	"stavstore/server/internal/source"
	"stavstore/server/internal/store"
	"stavstore/server/internal/web"
)

//go:embed repo-icon.png
var repoIcon []byte

const usage = `usage: stavstore <command> [args]

commands:
  serve                     run HTTP server + background poller (default)
  poll-once                 run a single poll cycle and publish the index, then exit
  fingerprint               print the repo signing certificate fingerprint
  validate [file]           validate a catalog file (default $CATALOG_FILE)
  import-obtainium <export.json>
                            print catalog YAML for apps in an Obtainium export
  retry <app-id>            forget processed/rejected assets of an app so the next poll
                            re-evaluates them (use after approving a signer change)
  healthcheck               exit 0 if the local server answers /healthz
  inspect <apk>...          print package, version, ABIs and the effective signer (for DEVICE_SDK)
  push list|send|remove <url>|clear
                            list UnifiedPush endpoints, push "sync" to all now, remove one, remove all
`

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	setDeviceSDK()
	var err error
	switch cmd {
	case "serve":
		err = serve(log)
	case "poll-once":
		err = pollOnce(log)
	case "fingerprint":
		err = fingerprint()
	case "validate":
		err = validate(os.Args[2:])
	case "import-obtainium":
		err = importObtainium(os.Args[2:])
	case "retry":
		err = retry(os.Args[2:])
	case "healthcheck":
		err = healthcheck()
	case "inspect":
		err = inspect(os.Args[2:])
	case "push":
		err = pushCmd(log, os.Args[2:])
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		log.Error(cmd+" failed", "err", err)
		os.Exit(1)
	}
}

type app struct {
	env    *config.Env
	store  *store.Store
	signer *index.Signer
	poller *poller.Poller
	push   *push.Notifier
}

func setup(log *slog.Logger) (*app, error) {
	env, err := config.LoadEnv()
	if err != nil {
		return nil, err
	}
	cat, err := config.LoadCatalog(env.CatalogFile)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(env.DataDir, 0o755); err != nil {
		return nil, err
	}
	signer, created, err := index.LoadOrCreateSigner(filepath.Join(env.DataDir, "keys"))
	if err != nil {
		return nil, fmt.Errorf("repo key: %w", err)
	}
	if created {
		log.Warn("generated NEW repo signing key; back up DATA_DIR/keys and rebuild the app with this fingerprint",
			"fingerprint", signer.Fingerprint())
	}
	st, err := store.Open(filepath.Join(env.DataDir, "state.db"))
	if err != nil {
		return nil, err
	}
	f := source.NewFetcher(st, env.UserAgent)
	p := poller.New(env, st, f, source.NewRegistry(f, env), signer, cat, log)
	if err := p.EnsureDirs(); err != nil {
		return nil, err
	}
	if err := web.EnsureRepoIcon(env.DataDir, repoIcon); err != nil {
		return nil, err
	}
	if env.GitHubToken == "" {
		log.Warn("GITHUB_TOKEN not set: GitHub allows only 60 API requests/hour unauthenticated")
	}
	n := &push.Notifier{Store: st, Hosts: env.PushHosts, Log: log, Client: &http.Client{
		Timeout: 20 * time.Second,
		// never follow a redirect off the allowed hosts
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	if n.Enabled() {
		p.OnIndexChanged = func() { n.NotifyAll(context.Background()) }
	}
	return &app{env: env, store: st, signer: signer, poller: p, push: n}, nil
}

func serve(log *slog.Logger) error {
	a, err := setup(log)
	if err != nil {
		return err
	}
	defer a.store.Close()
	log.Info("starting", "listen", a.env.Listen, "repo", a.env.RepoAddress(), "fingerprint", a.signer.Fingerprint(),
		"apps", len(a.poller.Catalog().Apps), "auth", a.env.RepoUser != "", "pushHosts", strings.Join(a.env.PushHosts, ","))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Publish whatever is already in the store so the repo is served immediately.
	if _, err := a.poller.Publish(); err != nil {
		log.Error("initial publish", "err", err)
	}

	trigger := make(chan struct{}, 1)
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGHUP, syscall.SIGUSR1)
	go func() {
		for s := range sigs {
			if s == syscall.SIGHUP {
				cat, err := config.LoadCatalog(a.env.CatalogFile)
				if err != nil {
					log.Error("catalog reload failed; keeping previous catalog", "err", err)
					continue
				}
				a.poller.SetCatalog(cat)
				log.Info("catalog reloaded", "apps", len(cat.Apps))
			}
			select {
			case trigger <- struct{}{}:
			default:
			}
		}
	}()
	go a.poller.Run(ctx, trigger)

	storeID := os.Getenv("STORE_APP_ID")
	if storeID == "" {
		storeID = "app.stavstore"
	}
	srv := &http.Server{
		Addr: a.env.Listen,
		Handler: (&web.Server{Env: a.env, Store: a.store, Signer: a.signer, Catalog: a.poller.Catalog,
			StoreAppID: storeID, Log: log, Push: a.push}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	select {
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func pollOnce(log *slog.Logger) error {
	a, err := setup(log)
	if err != nil {
		return err
	}
	defer a.store.Close()
	return a.poller.Cycle(context.Background())
}

func fingerprint() error {
	env, err := config.LoadEnv()
	if err != nil {
		return err
	}
	s, created, err := index.LoadOrCreateSigner(filepath.Join(env.DataDir, "keys"))
	if err != nil {
		return err
	}
	if created {
		fmt.Fprintln(os.Stderr, "note: generated a new repo key")
	}
	fmt.Println(s.Fingerprint())
	return nil
}

func validate(args []string) error {
	file := os.Getenv("CATALOG_FILE")
	if len(args) > 0 {
		file = args[0]
	}
	if file == "" {
		file = "/catalog/apps.yaml"
	}
	c, err := config.LoadCatalog(file)
	if err != nil {
		return err
	}
	fmt.Printf("ok: %d apps\n", len(c.Apps))
	return nil
}

func importObtainium(args []string) error {
	fs := flag.NewFlagSet("import-obtainium", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: stavstore import-obtainium <export.json>")
	}
	b, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	apps, skipped, err := obtainium.Convert(b)
	if err != nil {
		return err
	}
	out, err := yaml.Marshal(map[string]any{"apps": apps})
	if err != nil {
		return err
	}
	fmt.Print(string(out))
	for _, s := range skipped {
		fmt.Fprintf(os.Stderr, "skipped %s (%s): %s\n", s.ID, s.URL, s.Reason)
	}
	fmt.Fprintf(os.Stderr, "converted %d apps, skipped %d\n", len(apps), len(skipped))
	return nil
}

func retry(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: stavstore retry <app-id>")
	}
	env, err := config.LoadEnv()
	if err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(env.DataDir, "state.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.ForgetSeen(args[0]); err != nil {
		return err
	}
	fmt.Printf("cleared processed assets for %s; run ./dev poll\n", args[0])
	return nil
}

func healthcheck() error {
	addr := os.Getenv("LISTEN")
	if addr == "" {
		addr = ":8080"
	}
	u, err := healthURL(addr)
	if err != nil {
		return err
	}
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get(u)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

// healthURL is the /healthz URL for the LISTEN address: its own host when it binds a specific one (apps1 listens on
// 192.168.1.15 only, so 127.0.0.1 would be refused), else loopback.
func healthURL(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("LISTEN %q: %w", listen, err)
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz", nil
}

// inspect prints what the pipeline sees in local APK files: package, version, effective signer (for
// DEVICE_SDK), ABIs. Use it to find the signer to pin in catalog/apps.yaml.
func inspect(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: stavstore inspect <apk>...")
	}
	for _, f := range args {
		info, err := apk.Inspect(f)
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		fmt.Printf("%s\n  package: %s\n  version: %s (%d)\n  minSdk/targetSdk: %d/%d\n  abis: %s\n  signer (sdk %d): %s\n  sha256: %s\n",
			f, info.Package, info.VersionName, info.VersionCode, info.MinSDK, info.TargetSDK,
			strings.Join(info.NativeCode, " "), apk.DeviceSDK, info.Signer, info.SHA256)
	}
	return nil
}

func setDeviceSDK() {
	if v := os.Getenv("DEVICE_SDK"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			apk.DeviceSDK = n
		}
	}
}

func pushCmd(log *slog.Logger, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: stavstore push list|send|remove <url>|clear")
	}
	a, err := setup(log)
	if err != nil {
		return err
	}
	defer a.store.Close()
	switch args[0] {
	case "list":
		eps, err := a.store.PushEndpoints()
		if err != nil {
			return err
		}
		for _, e := range eps {
			lastOK := "never"
			if !e.LastOK.IsZero() {
				lastOK = e.LastOK.Format(time.RFC3339)
			}
			fmt.Printf("%s\tcreated=%s seen=%s lastOK=%s failures=%d\n", e.URL,
				e.Created.Format(time.RFC3339), e.Seen.Format(time.RFC3339), lastOK, e.Failures)
		}
		fmt.Fprintf(os.Stderr, "%d endpoint(s); allowed hosts: %s\n", len(eps), strings.Join(a.env.PushHosts, ","))
	case "send":
		if !a.push.Enabled() {
			return errors.New("push is off (PUSH_HOSTS=off)")
		}
		a.push.NotifyAll(context.Background())
	case "remove":
		if len(args) != 2 {
			return errors.New("usage: stavstore push remove <url>")
		}
		ok, err := a.store.RemovePushEndpoint(args[1])
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("no such endpoint")
		}
	case "clear":
		n, err := a.store.ClearPushEndpoints()
		if err != nil {
			return err
		}
		fmt.Printf("removed %d endpoint(s)\n", n)
	default:
		return fmt.Errorf("unknown push command %q", args[0])
	}
	return nil
}
