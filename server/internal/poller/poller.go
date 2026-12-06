// Package poller checks upstream sources, vets APKs and publishes the repo index.
package poller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"stavstore/server/internal/apk"
	"stavstore/server/internal/config"
	"stavstore/server/internal/index"
	"stavstore/server/internal/source"
	"stavstore/server/internal/store"
)

// Poller owns the poll → vet → publish pipeline.
type Poller struct {
	Env      *config.Env
	Store    *store.Store
	Fetcher  *source.Fetcher
	Sources  source.Registry
	Signer   *index.Signer
	Log      *slog.Logger
	Workers  int
	Download func(ctx context.Context, url string, hdr http.Header, dst string) (int64, error)
	// OnIndexChanged runs (in its own goroutine) after a poll cycle published a changed index.
	OnIndexChanged func()

	mu      sync.Mutex // serialises cycles
	catMu   sync.RWMutex
	catalog *config.Catalog
}

// New creates a poller.
func New(env *config.Env, st *store.Store, f *source.Fetcher, reg source.Registry, s *index.Signer, cat *config.Catalog, log *slog.Logger) *Poller {
	source.DefaultABI = env.DefaultABI
	return &Poller{Env: env, Store: st, Fetcher: f, Sources: reg, Signer: s, Log: log, Workers: 4,
		Download: f.Download, catalog: cat}
}

// Catalog returns the current catalog.
func (p *Poller) Catalog() *config.Catalog {
	p.catMu.RLock()
	defer p.catMu.RUnlock()
	return p.catalog
}

// SetCatalog swaps the catalog (on reload).
func (p *Poller) SetCatalog(c *config.Catalog) {
	p.catMu.Lock()
	p.catalog = c
	p.catMu.Unlock()
}

// Dirs.
func (p *Poller) repoDir() string  { return filepath.Join(p.Env.DataDir, "repo") }
func (p *Poller) iconDir() string  { return filepath.Join(p.repoDir(), "icons") }
func (p *Poller) tmpDir() string   { return filepath.Join(p.Env.DataDir, "tmp") }
func (p *Poller) quarDir() string  { return filepath.Join(p.Env.DataDir, "quarantine") }
func (p *Poller) cacheDir() string { return filepath.Join(p.Env.DataDir, "cache") }

// EnsureDirs creates the data layout.
func (p *Poller) EnsureDirs() error {
	for _, d := range []string{p.repoDir(), p.iconDir(), p.tmpDir(), p.quarDir(), p.cacheDir(), filepath.Join(p.Env.DataDir, "local")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// Run polls forever: immediately, then every interval ±20%. trigger forces a cycle.
func (p *Poller) Run(ctx context.Context, trigger <-chan struct{}) {
	for {
		if err := p.Cycle(ctx); err != nil && ctx.Err() == nil {
			p.Log.Error("poll cycle failed", "err", err)
		}
		jitter := time.Duration((rand.Float64()*0.4 - 0.2) * float64(p.Env.PollInterval))
		next := p.Env.PollInterval + jitter
		p.Log.Info("next poll scheduled", "in", next.Round(time.Second))
		t := time.NewTimer(next)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-trigger:
			t.Stop()
		case <-t.C:
		}
	}
}

// Cycle checks every enabled app once and republishes the index if anything changed.
func (p *Poller) Cycle(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.EnsureDirs(); err != nil {
		return err
	}
	cat := p.Catalog()
	var fdIDs []string
	for _, a := range cat.Apps {
		if a.Source == config.SourceFDroid && !a.Disabled {
			fdIDs = append(fdIDs, a.ID)
		}
	}
	if fd, ok := p.Sources[config.SourceFDroid].(*source.FDroid); ok {
		fd.CacheDir = p.cacheDir()
		fd.Want(fdIDs)
	}

	start := time.Now()
	jobs := make(chan *config.App)
	var wg sync.WaitGroup
	var cntMu sync.Mutex
	var published, failed int
	for i := 0; i < max(1, p.Workers); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for a := range jobs {
				n, err := p.CheckApp(ctx, a)
				cntMu.Lock()
				published += n
				if err != nil {
					failed++
				}
				cntMu.Unlock()
			}
		}()
	}
	for i := range cat.Apps {
		if cat.Apps[i].Disabled {
			continue
		}
		select {
		case jobs <- &cat.Apps[i]:
		case <-ctx.Done():
		}
	}
	close(jobs)
	wg.Wait()
	changed, err := p.Publish()
	p.Log.Info("poll cycle done", "apps", len(cat.Apps), "published", published, "failed", failed,
		"indexChanged", changed, "took", time.Since(start).Round(time.Millisecond))
	if changed && err == nil && p.OnIndexChanged != nil {
		go p.OnIndexChanged()
	}
	return err
}

// errSkip means "this candidate is unusable, try the next one".
var errSkip = errors.New("skip candidate")

// CheckApp polls one app. Returns the number of newly published versions.
func (p *Poller) CheckApp(ctx context.Context, app *config.App) (n int, err error) {
	log := p.Log.With("app", app.ID, "source", app.Source)
	state, err := p.Store.EnsureApp(app.ID)
	if err != nil {
		return 0, err
	}
	defer func() {
		if rerr := p.Store.RecordCheck(app.ID, err); rerr != nil {
			log.Error("record check", "err", rerr)
		}
		if err != nil {
			log.Warn("check failed", "err", err)
		}
	}()
	src, ok := p.Sources[app.Source]
	if !ok {
		return 0, fmt.Errorf("no source %q", app.Source)
	}
	rel, err := src.Latest(ctx, app)
	if err != nil {
		return 0, err
	}
	meta := rel.Meta
	meta.Label = state.Meta.Label
	if err := p.Store.SetMeta(app.ID, meta); err != nil {
		return 0, err
	}
	var lastSkip error
	for _, a := range rel.Assets {
		pub, err := p.processAsset(ctx, app, a, rel, log)
		if errors.Is(err, errSkip) {
			lastSkip = err
			continue
		}
		if err != nil {
			return 0, err
		}
		if pub {
			n++
		}
		lastSkip = nil
		break
	}
	if n > 0 || state.Icon == "" {
		if err := p.refreshIcon(ctx, app); err != nil {
			log.Warn("icon", "err", err)
		}
	}
	if lastSkip != nil {
		return n, lastSkip
	}
	return n, nil
}

func (p *Poller) processAsset(ctx context.Context, app *config.App, a source.Asset, rel *source.Release, log *slog.Logger) (bool, error) {
	if a.Key != "" {
		if res, seen, err := p.Store.Seen(app.ID, a.Key); err != nil {
			return false, err
		} else if seen {
			if strings.HasPrefix(res, "skip:abi") {
				return false, fmt.Errorf("%w: %s", errSkip, res)
			}
			if strings.HasPrefix(res, "rejected") {
				// Keep surfacing the rejection until upstream publishes something else.
				return false, fmt.Errorf("%s %s", a.Name, res)
			}
			return false, nil // already handled: up to date
		}
	}
	tmp, err := os.CreateTemp(p.tmpDir(), "dl-*.apk")
	if err != nil {
		return false, err
	}
	tmpPath := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpPath)

	if strings.HasPrefix(a.URL, "file://") {
		if err := copyFile(strings.TrimPrefix(a.URL, "file://"), tmpPath); err != nil {
			return false, err
		}
	} else {
		log.Info("downloading", "asset", a.Name, "version", rel.Version)
		if _, err := p.Download(ctx, a.URL, a.Headers, tmpPath); err != nil {
			return false, fmt.Errorf("download %s: %w", a.Name, err)
		}
	}
	mark := func(result string) error {
		if a.Key == "" {
			return nil
		}
		return p.Store.MarkSeen(app.ID, a.Key, result)
	}
	sum, err := fileSHA256(tmpPath)
	if err != nil {
		return false, err
	}
	if a.SHA256 != "" && !strings.EqualFold(a.SHA256, sum) {
		return false, fmt.Errorf("%s: sha256 %s does not match upstream %s", a.Name, sum, a.SHA256)
	}
	if dup, err := p.Store.HasSHA(app.ID, sum); err != nil {
		return false, err
	} else if dup {
		return false, mark("dup")
	}
	info, err := apk.Inspect(tmpPath)
	if err != nil {
		p.quarantine(tmpPath, app.ID, sum, log, err.Error())
		_ = mark("rejected: " + err.Error())
		return false, fmt.Errorf("%s: %w", a.Name, err)
	}
	reject := func(reason string) (bool, error) {
		p.quarantine(tmpPath, app.ID, sum, log, reason)
		_ = mark("rejected: " + reason)
		return false, fmt.Errorf("%s rejected: %s", a.Name, reason)
	}
	if info.Package != app.ID {
		return reject(fmt.Sprintf("package %s does not match catalog id %s", info.Package, app.ID))
	}
	if a.Signer != "" && !strings.EqualFold(a.Signer, info.Signer) {
		return reject(fmt.Sprintf("signer %s does not match upstream index signer %s", info.Signer, a.Signer))
	}
	state, err := p.Store.GetApp(app.ID)
	if err != nil {
		return false, err
	}
	expected := app.Signer
	if expected == "" {
		expected = state.Signer
	}
	switch {
	case expected == "":
		log.Info("pinning signer (trust on first use)", "signer", info.Signer)
		if err := p.Store.SetSigner(app.ID, info.Signer); err != nil {
			return false, err
		}
	case !strings.EqualFold(expected, info.Signer):
		return reject(fmt.Sprintf("SIGNER CHANGED: got %s, pinned %s", info.Signer, expected))
	default:
		// Catalog pin matched: keep the stored pin in sync (e.g. after an approved signer change).
		if !strings.EqualFold(state.Signer, info.Signer) {
			if err := p.Store.SetSigner(app.ID, info.Signer); err != nil {
				return false, err
			}
		}
	}
	want := app.ABI
	if want == "" {
		want = p.Env.DefaultABI
	}
	if len(info.NativeCode) > 0 && !contains(info.NativeCode, want) {
		_ = mark("skip:abi " + strings.Join(info.NativeCode, ","))
		return false, fmt.Errorf("%w: %s has no %s native code", errSkip, a.Name, want)
	}
	versions, err := p.Store.Versions(app.ID)
	if err != nil {
		return false, err
	}
	if len(versions) > 0 && info.VersionCode <= versions[0].VersionCode && !app.AllowDowngrade {
		log.Info("not newer than published", "versionCode", info.VersionCode, "published", versions[0].VersionCode)
		return false, mark("skip:not-newer")
	}

	apkName := fmt.Sprintf("%s_%d.apk", app.ID, info.VersionCode)
	if err := os.Rename(tmpPath, filepath.Join(p.repoDir(), apkName)); err != nil {
		if err := copyFile(tmpPath, filepath.Join(p.repoDir(), apkName)); err != nil {
			return false, err
		}
	}
	_ = os.Chmod(filepath.Join(p.repoDir(), apkName), 0o644)
	perms := make([]store.Permission, 0, len(info.Permissions))
	for _, pm := range info.Permissions {
		perms = append(perms, store.Permission{Name: pm.Name, MaxSDK: pm.MaxSDK, SDK23: pm.SDK23})
	}
	vname := info.VersionName
	if vname == "" {
		vname = rel.Version
	}
	if err := p.Store.AddVersion(store.Version{
		AppID: app.ID, VersionCode: info.VersionCode, VersionName: vname, APKName: apkName,
		SHA256: info.SHA256, Size: info.Size, MinSDK: info.MinSDK, TargetSDK: info.TargetSDK, MaxSDK: info.MaxSDK,
		Permissions: perms, Features: info.Features, NativeCode: info.NativeCode, Signer: info.Signer,
		Added: time.Now().UnixMilli(), SourceURL: a.URL, Changelog: truncate(rel.Changelog, 4000),
	}); err != nil {
		return false, err
	}
	if label := info.Label; label != "" && !strings.HasPrefix(label, "@") {
		st, _ := p.Store.GetApp(app.ID)
		if st != nil && st.Meta.Label != label {
			st.Meta.Label = label
			_ = p.Store.SetMeta(app.ID, st.Meta)
		}
	}
	if len(info.IconPNG) > 0 {
		_ = index.WriteAtomic(filepath.Join(p.iconDir(), app.ID+".apk.png"), info.IconPNG)
	}
	if err := mark("published"); err != nil {
		return false, err
	}
	log.Info("published", "version", vname, "versionCode", info.VersionCode, "sha256", info.SHA256)
	return true, p.prune(app.ID)
}

func (p *Poller) prune(id string) error {
	vs, err := p.Store.Versions(id)
	if err != nil {
		return err
	}
	for i, v := range vs {
		if i < p.Env.KeepVersions {
			continue
		}
		_ = os.Remove(filepath.Join(p.repoDir(), v.APKName))
		if err := p.Store.DeleteVersion(id, v.VersionCode); err != nil {
			return err
		}
		p.Log.Info("pruned old version", "app", id, "versionCode", v.VersionCode)
	}
	return nil
}

func (p *Poller) quarantine(path, id, sum string, log *slog.Logger, reason string) {
	dst := filepath.Join(p.quarDir(), fmt.Sprintf("%s-%s.apk", id, sum[:16]))
	if err := copyFile(path, dst); err != nil {
		log.Error("quarantine copy failed", "err", err)
	}
	_ = os.WriteFile(dst+".reason.txt", []byte(reason+"\n"), 0o644)
	log.Warn("APK quarantined", "file", dst, "reason", reason)
}

// refreshIcon picks the icon: catalog override URL > icon extracted from the APK > source icon.
func (p *Poller) refreshIcon(ctx context.Context, app *config.App) error {
	dst := filepath.Join(p.iconDir(), app.ID+".png")
	st, err := p.Store.GetApp(app.ID)
	if err != nil || st == nil {
		return err
	}
	fetch := func(u string) error {
		tmp := dst + ".part"
		defer os.Remove(tmp)
		if _, err := p.Download(ctx, u, nil, tmp); err != nil {
			return err
		}
		b, err := os.ReadFile(tmp)
		if err != nil || !isImage(b) {
			return fmt.Errorf("icon %s is not an image", u)
		}
		return index.WriteAtomic(dst, b)
	}
	switch {
	case app.Icon != "":
		err = fetch(app.Icon)
	case fileExists(filepath.Join(p.iconDir(), app.ID+".apk.png")):
		var b []byte
		if b, err = os.ReadFile(filepath.Join(p.iconDir(), app.ID+".apk.png")); err == nil {
			err = index.WriteAtomic(dst, b)
		}
	case st.Meta.IconURL != "":
		err = fetch(st.Meta.IconURL)
	default:
		return nil
	}
	if err != nil {
		return err
	}
	return p.Store.SetIcon(app.ID, app.ID+".png")
}

// Publish rebuilds the index from the store; it only rewrites files when content changed.
func (p *Poller) Publish() (bool, error) {
	cat := p.Catalog()
	repo := index.Repo{Name: cat.Repo.Name, Description: cat.Repo.Description, Address: p.Env.RepoAddress()}
	apps, err := p.indexApps(cat)
	if err != nil {
		return false, err
	}
	content, err := index.BuildV1(repo, apps) // timestamp 0: content fingerprint
	if err != nil {
		return false, err
	}
	sum := sha256.Sum256(content)
	hashFile := filepath.Join(p.Env.DataDir, "index.contenthash")
	prev, _ := os.ReadFile(hashFile)
	_, jarErr := os.Stat(filepath.Join(p.repoDir(), "index-v1.jar"))
	if string(prev) == hex.EncodeToString(sum[:]) && jarErr == nil {
		return false, nil
	}
	if err := index.Publish(p.repoDir(), p.Signer, repo, apps); err != nil {
		return false, err
	}
	return true, os.WriteFile(hashFile, []byte(hex.EncodeToString(sum[:])), 0o644)
}

func (p *Poller) indexApps(cat *config.Catalog) ([]index.App, error) {
	var out []index.App
	for _, c := range cat.Apps {
		if c.Disabled {
			continue
		}
		st, err := p.Store.GetApp(c.ID)
		if err != nil {
			return nil, err
		}
		if st == nil {
			continue
		}
		vs, err := p.Store.Versions(c.ID)
		if err != nil {
			return nil, err
		}
		if len(vs) == 0 {
			continue
		}
		m := st.Meta
		name := c.Name
		if name == "" && c.Source == config.SourceFDroid {
			name = m.Name
		}
		name = first(name, m.Label, m.Name, c.ID)
		a := index.App{
			PackageName: c.ID, Name: name, Summary: first(c.Summary, m.Summary),
			Description: first(c.Description, m.Description, c.Summary, m.Summary),
			License:     first(c.License, m.License), Author: first(c.Author, m.Author),
			WebSite: first(c.WebSite, m.WebSite), SourceCode: m.SourceCode, IssueTracker: m.IssueTracker,
			Changelog: m.Changelog, Categories: c.Categories, Added: st.Added,
			LastUpdated: vs[0].Added, Versions: vs,
		}
		if len(a.Categories) == 0 {
			a.Categories = m.Categories
		}
		if st.Icon != "" {
			if b, err := os.ReadFile(filepath.Join(p.iconDir(), st.Icon)); err == nil {
				s := sha256.Sum256(b)
				a.Icon, a.IconSHA256, a.IconSize = st.Icon, hex.EncodeToString(s[:]), int64(len(b))
			}
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PackageName < out[j].PackageName })
	return out, nil
}

func first(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func isImage(b []byte) bool {
	switch {
	case len(b) > 8 && string(b[1:4]) == "PNG":
		return true
	case len(b) > 3 && b[0] == 0xff && b[1] == 0xd8:
		return true
	case len(b) > 12 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return true
	}
	return false
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
