package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"stavstore/server/internal/config"
	"stavstore/server/internal/index"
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
	}
	for _, c := range cases {
		if got := do(c.path, c.auth).Code; got != c.code {
			t.Errorf("%s auth=%v: got %d want %d", c.path, c.auth, got, c.code)
		}
	}
}
