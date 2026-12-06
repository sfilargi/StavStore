package poller

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"stavstore/server/internal/config"
	"stavstore/server/internal/index"
	"stavstore/server/internal/source"
	"stavstore/server/internal/store"
)

const pkg = "com.programminghoch10.RotationControl"
const fixtureSigner = "70692bac877fad4481f01c181125ebb66d0e234f45f7e88e4200fb566c7207c9"

// fakeGitHub serves a releases API whose latest asset can be switched between fixtures.
type fakeGitHub struct {
	srv     *httptest.Server
	version atomic.Int32 // 37 or 43
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{}
	f.version.Store(37)
	png, _ := os.ReadFile("../../cmd/stavstore/repo-icon.png")
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := f.version.Load()
		switch {
		case strings.HasSuffix(r.URL.Path, "/releases"):
			fmt.Fprintf(w, `[{"tag_name":"v%d","body":"changes in %d","assets":[{"id":%d,"name":"RotationControl.apk","browser_download_url":"%s/dl/rotation_%d.apk"}]}]`,
				v, v, v, f.srv.URL, v)
		case strings.HasPrefix(r.URL.Path, "/repos/"):
			fmt.Fprintf(w, `{"name":"r","description":"Rotation control","html_url":"https://github.com/o/r","owner":{"login":"o","avatar_url":"%s/avatar.png"},"license":{"spdx_id":"EUPL-1.2"}}`, f.srv.URL)
		case strings.HasPrefix(r.URL.Path, "/dl/"):
			http.ServeFile(w, r, filepath.Join("../../testdata", filepath.Base(r.URL.Path)))
		case r.URL.Path == "/avatar.png":
			w.Write(png)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func setup(t *testing.T, catalogYAML string, gh *fakeGitHub) (*Poller, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	env := &config.Env{DataDir: dir, PublicURL: "http://repo.test", PollInterval: time.Hour, KeepVersions: 3, DefaultABI: "arm64-v8a", UserAgent: "test"}
	cat, err := config.ParseCatalog([]byte(catalogYAML))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	signer, _, err := index.LoadOrCreateSigner(filepath.Join(dir, "keys"))
	if err != nil {
		t.Fatal(err)
	}
	f := source.NewFetcher(st, "test")
	reg := source.NewRegistry(f, env)
	reg[config.SourceGitHub] = &source.GitHub{F: f, APIBase: gh.srv.URL}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if testing.Verbose() {
		log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	return New(env, st, f, reg, signer, cat, log), st
}

func readIndex(t *testing.T, p *Poller) map[string]any {
	t.Helper()
	jar, err := os.ReadFile(filepath.Join(p.Env.DataDir, "repo", "index-v1.jar"))
	if err != nil {
		t.Fatal(err)
	}
	cert, content, err := index.VerifyJar(jar, "index-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	if index.CertFingerprint(cert) != p.Signer.Fingerprint() {
		t.Fatal("index signed by unexpected key")
	}
	var m map[string]any
	if err := json.Unmarshal(content, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestPublishAndUpgrade(t *testing.T) {
	gh := newFakeGitHub(t)
	p, st := setup(t, "apps:\n  - {id: "+pkg+", source: github, url: https://github.com/o/r, categories: [System]}\n", gh)
	ctx := context.Background()
	pushed := make(chan struct{}, 10)
	p.OnIndexChanged = func() { pushed <- struct{}{} }
	expectPush := func(want bool) {
		t.Helper()
		select {
		case <-pushed:
			if !want {
				t.Fatal("OnIndexChanged ran for an unchanged index")
			}
		case <-time.After(time.Second):
			if want {
				t.Fatal("OnIndexChanged did not run after the index changed")
			}
		}
	}

	if err := p.Cycle(ctx); err != nil {
		t.Fatal(err)
	}
	expectPush(true)
	vs, _ := st.Versions(pkg)
	if len(vs) != 1 || vs[0].VersionCode != 37 || vs[0].Signer != fixtureSigner {
		t.Fatalf("after cycle 1: %+v", vs)
	}
	a, _ := st.GetApp(pkg)
	if a.Signer != fixtureSigner || a.LastError != "" || a.Icon == "" {
		t.Fatalf("app state %+v", a)
	}
	idx := readIndex(t, p)
	pk := idx["packages"].(map[string]any)[pkg].([]any)[0].(map[string]any)
	if pk["signer"] != fixtureSigner || pk["apkName"] != pkg+"_37.apk" || pk["hashType"] != "sha256" {
		t.Fatalf("index package %+v", pk)
	}
	apps := idx["apps"].([]any)[0].(map[string]any)
	if apps["name"] != "RotationControl" || apps["license"] != "EUPL-1.2" || apps["icon"] != pkg+".png" {
		t.Fatalf("index app %+v", apps)
	}
	if _, err := os.Stat(filepath.Join(p.Env.DataDir, "repo", pkg+"_37.apk")); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"entry.jar", "index-v2.json", "entry.json", "index-v1.json"} {
		if _, err := os.Stat(filepath.Join(p.Env.DataDir, "repo", f)); err != nil {
			t.Fatal(err)
		}
	}
	if _, entry, err := index.VerifyJar(mustRead(t, filepath.Join(p.Env.DataDir, "repo", "entry.jar")), "entry.json"); err != nil || !strings.Contains(string(entry), "/index-v2.json") {
		t.Fatalf("entry.jar: %v", err)
	}

	// Unchanged upstream: nothing republished.
	if err := p.Cycle(ctx); err != nil {
		t.Fatal(err)
	}
	expectPush(false)
	if changed, _ := p.Publish(); changed {
		t.Fatal("index should be unchanged")
	}

	// New upstream release.
	gh.version.Store(43)
	if err := p.Cycle(ctx); err != nil {
		t.Fatal(err)
	}
	expectPush(true)
	vs, _ = st.Versions(pkg)
	if len(vs) != 2 || vs[0].VersionCode != 43 || vs[0].Changelog != "changes in 43" {
		t.Fatalf("after upgrade: %+v", vs)
	}

	// Pruning.
	p.Env.KeepVersions = 1
	if err := p.prune(pkg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.Env.DataDir, "repo", pkg+"_37.apk")); !os.IsNotExist(err) {
		t.Fatal("old apk should be pruned")
	}
}

func TestSignerMismatchQuarantines(t *testing.T) {
	gh := newFakeGitHub(t)
	p, st := setup(t, "apps:\n  - {id: "+pkg+", source: github, url: https://github.com/o/r, signer: '"+strings.Repeat("0", 64)+"'}\n", gh)
	for i := 0; i < 2; i++ {
		_ = p.Cycle(context.Background())
		a, _ := st.GetApp(pkg)
		if !strings.Contains(a.LastError, "SIGNER CHANGED") {
			t.Fatalf("cycle %d: expected signer error, got %q", i, a.LastError)
		}
	}
	if vs, _ := st.Versions(pkg); len(vs) != 0 {
		t.Fatal("must not publish")
	}
	q, _ := filepath.Glob(filepath.Join(p.Env.DataDir, "quarantine", "*.apk"))
	if len(q) != 1 {
		t.Fatalf("expected 1 quarantined apk, got %v", q)
	}
}

func TestTOFUThenSignerChangeRejected(t *testing.T) {
	gh := newFakeGitHub(t)
	p, st := setup(t, "apps:\n  - {id: "+pkg+", source: github, url: https://github.com/o/r}\n", gh)
	if err := p.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Simulate a different pinned signer (as if upstream key changed).
	_ = st.SetSigner(pkg, strings.Repeat("1", 64))
	gh.version.Store(43)
	_ = p.Cycle(context.Background())
	a, _ := st.GetApp(pkg)
	if !strings.Contains(a.LastError, "SIGNER CHANGED") {
		t.Fatalf("got %q", a.LastError)
	}
	if vs, _ := st.Versions(pkg); len(vs) != 1 {
		t.Fatal("43 must not be published")
	}
}

func TestPackageMismatchRejected(t *testing.T) {
	gh := newFakeGitHub(t)
	p, st := setup(t, "apps:\n  - {id: org.example.other, source: github, url: https://github.com/o/r}\n", gh)
	_ = p.Cycle(context.Background())
	a, _ := st.GetApp("org.example.other")
	if !strings.Contains(a.LastError, "does not match catalog id") {
		t.Fatalf("got %q", a.LastError)
	}
}

func TestLocalSource(t *testing.T) {
	gh := newFakeGitHub(t)
	p, st := setup(t, "apps:\n  - {id: "+pkg+", source: local}\n", gh)
	_ = p.EnsureDirs()
	b, _ := os.ReadFile("../../testdata/rotation_43.apk")
	_ = os.WriteFile(filepath.Join(p.Env.DataDir, "local", pkg+"-43.apk"), b, 0o644)
	_ = os.WriteFile(filepath.Join(p.Env.DataDir, "local", "unrelated.apk"), b, 0o644)
	if err := p.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	vs, _ := st.Versions(pkg)
	if len(vs) != 1 || vs[0].VersionCode != 43 {
		t.Fatalf("%+v", vs)
	}
	if _, err := os.Stat(filepath.Join(p.Env.DataDir, "local", pkg+"-43.apk")); err != nil {
		t.Fatal("local source file must not be moved")
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestApprovedSignerChangeViaCatalogAndRetry(t *testing.T) {
	gh := newFakeGitHub(t)
	wrong := strings.Repeat("0", 64)
	p, st := setup(t, "apps:\n  - {id: "+pkg+", source: github, url: https://github.com/o/r, signer: '"+wrong+"'}\n", gh)
	_ = p.Cycle(context.Background())
	if vs, _ := st.Versions(pkg); len(vs) != 0 {
		t.Fatal("must not publish with wrong pin")
	}
	// Operator approves the real signer in the catalog and clears the rejection.
	cat, _ := config.ParseCatalog([]byte("apps:\n  - {id: " + pkg + ", source: github, url: https://github.com/o/r, signer: '" + fixtureSigner + "'}\n"))
	p.SetCatalog(cat)
	_ = st.ForgetSeen(pkg)
	if err := p.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	a, _ := st.GetApp(pkg)
	if vs, _ := st.Versions(pkg); len(vs) != 1 || a.Signer != fixtureSigner || a.LastError != "" {
		t.Fatalf("after approval: versions=%v state=%+v", vs, a)
	}
}

// TestExportClientFixture writes a published index (from the fixture APKs) for the Android
// client's unit test (app/app/src/test/.../StavStoreIndexTest). Run via scripts/client-fixture.sh.
func TestExportClientFixture(t *testing.T) {
	out := os.Getenv("STAVSTORE_EXPORT_FIXTURE")
	if out == "" {
		t.Skip("STAVSTORE_EXPORT_FIXTURE not set")
	}
	gh := newFakeGitHub(t)
	p, _ := setup(t, "apps:\n  - {id: "+pkg+", source: github, url: https://github.com/o/r, categories: [System]}\n", gh)
	if err := p.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	gh.version.Store(43)
	if err := p.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"index-v1.jar", "entry.jar", "index-v2.json"} {
		if err := os.WriteFile(filepath.Join(out, f), mustRead(t, filepath.Join(p.Env.DataDir, "repo", f)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(out, "fingerprint.txt"), []byte(p.Signer.Fingerprint()+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}
