package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"stavstore/server/internal/config"
	"stavstore/server/internal/index"
	"stavstore/server/internal/push"
	"stavstore/server/internal/store"
)

func TestAuthAndIcons(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "repo", "icons"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "repo", "index-v1.jar"), []byte("jar"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "repo", "icons", "a.b.png"), []byte("png"), 0o644)
	st, _ := store.Open(filepath.Join(dir, "s.db"))
	defer st.Close()
	signer, _, _ := index.LoadOrCreateSigner(filepath.Join(dir, "keys"))
	cat, _ := config.ParseCatalog([]byte("apps: []\n"))
	s := &Server{Env: &config.Env{DataDir: dir, RepoUser: "u", RepoPass: "p", PublicURL: "http://h:8080"}, Store: st,
		Signer: signer, Catalog: func() *config.Catalog { return cat }, StoreAppID: "app.stavstore",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	h := s.Handler()
	do := func(path string, auth bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		if auth {
			r.SetBasicAuth("u", "p")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	cases := []struct {
		path string
		auth bool
		code int
	}{
		{"/fdroid/repo/index-v1.jar", false, http.StatusUnauthorized},
		{"/fdroid/repo/index-v1.jar", true, http.StatusOK},
		{"/fdroid/repo/icons-480/a.b.png", false, http.StatusOK},
		{"/fdroid/repo/icons/a.b.png", false, http.StatusOK},
		// ServeMux cleans ".." with a redirect to the canonical (auth-protected) path.
		{"/fdroid/repo/icons-480/../index-v1.jar", false, http.StatusTemporaryRedirect},
		{"/fdroid/repo/", true, http.StatusNotFound},
		{"/status", true, http.StatusOK},
		{"/status", false, http.StatusUnauthorized},
		{"/healthz", false, http.StatusOK},
		{"/download/stavstore.apk", true, http.StatusNotFound},
		{"/stavstore.apk", true, http.StatusNotFound},
		{"/stavstore.apk", false, http.StatusUnauthorized},
		{"/", true, http.StatusOK},
		{"/", false, http.StatusUnauthorized},
	}
	for _, c := range cases {
		if got := do(c.path, c.auth).Code; got != c.code {
			t.Errorf("%s auth=%v: got %d want %d", c.path, c.auth, got, c.code)
		}
	}
}

func TestHomeServesStoreApp(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "repo"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "repo", "app.stavstore_78002.apk"), []byte("apk-bytes"), 0o644)
	st, _ := store.Open(filepath.Join(dir, "s.db"))
	defer st.Close()
	_, _ = st.EnsureApp("app.stavstore")
	if err := st.AddVersion(store.Version{AppID: "app.stavstore", VersionCode: 78002, VersionName: "0.7.8-stav.2",
		APKName: "app.stavstore_78002.apk", Size: 9}); err != nil {
		t.Fatal(err)
	}
	signer, _, _ := index.LoadOrCreateSigner(filepath.Join(dir, "keys"))
	cat, _ := config.ParseCatalog([]byte("repo:\n  name: StavStore\napps: []\n"))
	s := &Server{Env: &config.Env{DataDir: dir, PublicURL: "https://apk.example"}, Store: st, Signer: signer,
		Catalog: func() *config.Catalog { return cat }, StoreAppID: "app.stavstore",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	h := s.Handler()
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	home := get("/")
	body := home.Body.String()
	for _, want := range []string{`href="/stavstore.apk"`, "0.7.8-stav.2", "fdroidrepos://apk.example/fdroid/repo?fingerprint=" + signer.Fingerprint()} {
		if !strings.Contains(body, want) {
			t.Errorf("home page missing %q", want)
		}
	}
	for _, p := range []string{"/stavstore.apk", "/download/stavstore.apk"} {
		w := get(p)
		if w.Code != http.StatusOK || w.Body.String() != "apk-bytes" ||
			w.Header().Get("Content-Type") != "application/vnd.android.package-archive" {
			t.Errorf("%s: code %d type %q body %q", p, w.Code, w.Header().Get("Content-Type"), w.Body.String())
		}
	}
}

func TestPushRegister(t *testing.T) {
	dir := t.TempDir()
	st, _ := store.Open(filepath.Join(dir, "s.db"))
	defer st.Close()
	cat, _ := config.ParseCatalog([]byte("apps: []\n"))
	lg := slog.New(slog.NewTextHandler(io.Discard, nil))
	mk := func(hosts ...string) http.Handler {
		return (&Server{Env: &config.Env{DataDir: dir, PublicURL: "http://h"}, Store: st,
			Catalog: func() *config.Catalog { return cat }, Log: lg,
			Push: &push.Notifier{Store: st, Hosts: hosts, Log: lg}}).Handler()
	}
	h := mk("ntfy.stav.cc")
	do := func(h http.Handler, path, body string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
		return w.Code
	}
	ep := `{"endpoint":"https://ntfy.stav.cc/upAbcDef123456?up=1"}`
	cases := []struct {
		path, body string
		code       int
	}{
		{"/push/register", ep, http.StatusNoContent},
		{"/push/register", ep, http.StatusNoContent}, // idempotent
		{"/push/register", `{"endpoint":"https://evil.example/x"}`, http.StatusBadRequest},
		{"/push/register", `{"endpoint":"http://ntfy.stav.cc/up"}`, http.StatusBadRequest},
		{"/push/register", `not json`, http.StatusBadRequest},
		{"/push/register", `{"endpoint":"https://ntfy.stav.cc/` + strings.Repeat("a", 3000) + `"}`, http.StatusBadRequest},
	}
	for _, c := range cases {
		if got := do(h, c.path, c.body); got != c.code {
			t.Errorf("POST %s %.60s = %d, want %d", c.path, c.body, got, c.code)
		}
	}
	if eps, _ := st.PushEndpoints(); len(eps) != 1 {
		t.Fatalf("endpoints = %d, want 1", len(eps))
	}
	if got := do(h, "/push/unregister", ep); got != http.StatusNoContent {
		t.Errorf("unregister = %d", got)
	}
	if eps, _ := st.PushEndpoints(); len(eps) != 0 {
		t.Fatalf("endpoints after unregister = %d", len(eps))
	}
	if got := do(mk(), "/push/register", ep); got != http.StatusNotFound {
		t.Errorf("push off: register = %d, want 404", got)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/push/register", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /push/register = %d", w.Code)
	}
}
