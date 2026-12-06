// Package web serves the F-Droid repo, a status page and the StavStore APK download.
package web

import (
	"crypto/subtle"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"stavstore/server/internal/config"
	"stavstore/server/internal/index"
	"stavstore/server/internal/store"
)

// Server is the HTTP front end.
type Server struct {
	Env        *config.Env
	Store      *store.Store
	Signer     *index.Signer
	Catalog    func() *config.Catalog
	StoreAppID string
	Log        *slog.Logger
}

var iconsDirRe = regexp.MustCompile(`^/fdroid/repo/icons(-\d+)?/`)

// Handler builds the HTTP mux.
func (s *Server) Handler() http.Handler {
	repoDir := filepath.Join(s.Env.DataDir, "repo")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })

	// Icons are public: image loaders in F-Droid clients do not send repo credentials.
	// Droid-ify requests /icons-<dpi>/<name>; all densities map to the same file.
	mux.HandleFunc("GET /fdroid/repo/{dir}/{file}", func(w http.ResponseWriter, r *http.Request) {
		if !iconsDirRe.MatchString(r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		name := path.Base(r.PathValue("file"))
		w.Header().Set("Cache-Control", "public, max-age=3600")
		http.ServeFile(w, r, filepath.Join(repoDir, "icons", name))
	})

	repoFS := http.StripPrefix("/fdroid/repo/", noListing(http.FileServer(http.Dir(repoDir))))
	mux.Handle("GET /fdroid/repo/", s.auth(repoFS))
	mux.Handle("GET /status", s.auth(http.HandlerFunc(s.status)))
	mux.Handle("GET /download/stavstore.apk", s.auth(http.HandlerFunc(s.downloadStoreApp)))
	mux.Handle("GET /{$}", s.auth(http.HandlerFunc(s.status)))
	return logRequests(s.Log, mux)
}

func noListing(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") || r.URL.Path == "" {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".jar") || strings.HasSuffix(r.URL.Path, ".json") {
			w.Header().Set("Cache-Control", "no-cache")
		}
		h.ServeHTTP(w, r)
	})
}

func (s *Server) auth(h http.Handler) http.Handler {
	if s.Env.RepoUser == "" {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || subtle.ConstantTimeCompare([]byte(u), []byte(s.Env.RepoUser)) != 1 ||
			subtle.ConstantTimeCompare([]byte(p), []byte(s.Env.RepoPass)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="StavStore"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func (s *Server) downloadStoreApp(w http.ResponseWriter, r *http.Request) {
	vs, err := s.Store.Versions(s.StoreAppID)
	if err != nil || len(vs) == 0 {
		http.Error(w, "StavStore APK not published yet (see docs/OPERATIONS.md)", http.StatusNotFound)
		return
	}
	f := filepath.Join(s.Env.DataDir, "repo", vs[0].APKName)
	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	w.Header().Set("Content-Disposition", `attachment; filename="stavstore.apk"`)
	http.ServeFile(w, r, f)
}

type statusRow struct {
	ID, Name, Source, Version, Signer, LastCheck, LastError string
	VersionCode                                             int64
	Disabled                                                bool
}

var statusTmpl = template.Must(template.New("status").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>StavStore</title>
<style>
body{font:14px system-ui,sans-serif;margin:1rem;color:#111;background:#fafafa}
table{border-collapse:collapse;width:100%}td,th{padding:.35rem .5rem;border-bottom:1px solid #ddd;text-align:left;vertical-align:top}
th{background:#eee}.err{color:#b00020;font-size:12px}code{font-size:12px;word-break:break-all}.muted{color:#666}
</style></head><body>
<h1>{{.RepoName}}</h1>
<p>Repo address: <code>{{.Address}}</code><br>
Fingerprint: <code>{{.Fingerprint}}</code><br>
<a href="{{.AddLink}}">Add repo to an F-Droid client</a> ·
<a href="/download/stavstore.apk">Download StavStore app</a></p>
<table><tr><th>App</th><th>Source</th><th>Version</th><th>Last check</th></tr>
{{range .Rows}}<tr><td><b>{{.Name}}</b><br><span class="muted">{{.ID}}</span>{{if .Disabled}} (disabled){{end}}</td>
<td>{{.Source}}</td><td>{{if .Version}}{{.Version}} <span class="muted">({{.VersionCode}})</span>{{else}}—{{end}}</td>
<td>{{.LastCheck}}{{if .LastError}}<div class="err">{{.LastError}}</div>{{end}}</td></tr>
{{end}}</table>
<p class="muted">Generated {{.Now}}</p>
</body></html>`))

func (s *Server) status(w http.ResponseWriter, _ *http.Request) {
	cat := s.Catalog()
	var rows []statusRow
	for _, a := range cat.Apps {
		row := statusRow{ID: a.ID, Name: a.Name, Source: a.Source, Disabled: a.Disabled, LastCheck: "never"}
		if st, _ := s.Store.GetApp(a.ID); st != nil {
			if row.Name == "" {
				row.Name = firstNonEmpty(st.Meta.Label, st.Meta.Name)
			}
			if st.LastCheck > 0 {
				row.LastCheck = time.Unix(st.LastCheck, 0).Format("2006-01-02 15:04")
			}
			row.LastError = st.LastError
			row.Signer = st.Signer
		}
		if vs, _ := s.Store.Versions(a.ID); len(vs) > 0 {
			row.Version, row.VersionCode = vs[0].VersionName, vs[0].VersionCode
		}
		if row.Name == "" {
			row.Name = a.ID
		}
		rows = append(rows, row)
	}
	addr := s.Env.RepoAddress()
	u, _ := url.Parse(addr)
	add := addr
	if u != nil {
		scheme := "fdroidrepo"
		if u.Scheme == "https" {
			scheme = "fdroidrepos"
		}
		add = scheme + "://" + u.Host + u.Path + "?fingerprint=" + s.Signer.Fingerprint()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = statusTmpl.Execute(w, map[string]any{
		"RepoName": cat.Repo.Name, "Address": addr, "Fingerprint": s.Signer.Fingerprint(),
		"AddLink": template.URL(add), "Rows": rows, "Now": time.Now().Format(time.RFC3339),
	})
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(c int) { w.code = c; w.ResponseWriter.WriteHeader(c) }

func logRequests(log *slog.Logger, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w, code: 200}
		start := time.Now()
		h.ServeHTTP(sw, r)
		if r.URL.Path != "/healthz" {
			log.Info("http", "method", r.Method, "path", r.URL.Path, "status", sw.code, "took", time.Since(start).Round(time.Millisecond))
		}
	})
}

// EnsureRepoIcon writes a default repo icon if none exists.
func EnsureRepoIcon(dataDir string, png []byte) error {
	p := filepath.Join(dataDir, "repo", "icons", "icon.png")
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, png, 0o644)
}
