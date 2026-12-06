// Package web serves the F-Droid repo, a status page and the StavStore APK download.
package web

import (
	"encoding/json"
	"errors"
	"crypto/subtle"
	"fmt"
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
	"stavstore/server/internal/push"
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
	Push       *push.Notifier // nil or no hosts: push registration answers 404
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
	mux.Handle("GET /stavstore.apk", s.auth(http.HandlerFunc(s.downloadStoreApp)))
	mux.Handle("GET /download/stavstore.apk", s.auth(http.HandlerFunc(s.downloadStoreApp)))
	mux.Handle("GET /{$}", s.auth(http.HandlerFunc(s.home)))
	mux.Handle("POST /push/register", s.auth(http.HandlerFunc(s.pushRegister)))
	mux.Handle("POST /push/unregister", s.auth(http.HandlerFunc(s.pushUnregister)))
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

var homeTmpl = template.Must(template.New("home").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.RepoName}}</title>
<style>
body{font:16px system-ui,sans-serif;margin:0;color:#111;background:#fafafa}
main{max-width:34rem;margin:0 auto;padding:2rem 1.25rem}
h1{margin:0 0 .25rem}.muted{color:#666}code{font-size:13px;word-break:break-all}
.dl{display:block;margin:1.5rem 0;padding:1rem;border-radius:.75rem;background:#126E82;color:#fff;
text-align:center;text-decoration:none;font-size:1.15rem;font-weight:600}
.dl small{display:block;font-weight:400;opacity:.85;font-size:.85rem}
ol{padding-left:1.25rem}li{margin:.35rem 0}
</style></head><body><main>
<h1>{{.RepoName}}</h1>
<p class="muted">Self-hosted app store for Android.</p>
{{if .Version}}<a class="dl" href="/stavstore.apk">Download StavStore<small>{{.Version}} · {{.Size}}</small></a>
<ol>
<li>Open the downloaded <code>stavstore.apk</code> and allow your browser to install unknown apps.</li>
<li>Open StavStore; this repo is already configured.</li>
<li>Allow StavStore to install unknown apps, so it can update apps silently.</li>
</ol>{{else}}<p><b>The StavStore app has not been published yet.</b></p>{{end}}
<p class="muted">Repo: <code>{{.Address}}</code><br>Fingerprint: <code>{{.Fingerprint}}</code><br>
<a href="{{.AddLink}}">Add to another F-Droid client</a> · <a href="/status">Catalog status</a></p>
</main></body></html>`))

func (s *Server) home(w http.ResponseWriter, _ *http.Request) {
	data := map[string]any{
		"RepoName": s.Catalog().Repo.Name, "Address": s.Env.RepoAddress(),
		"Fingerprint": s.Signer.Fingerprint(), "AddLink": s.addLink(),
	}
	if vs, err := s.Store.Versions(s.StoreAppID); err == nil && len(vs) > 0 {
		data["Version"] = vs[0].VersionName
		if fi, err := os.Stat(filepath.Join(s.Env.DataDir, "repo", vs[0].APKName)); err == nil {
			data["Size"] = fmt.Sprintf("%.1f MB", float64(fi.Size())/1e6)
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = homeTmpl.Execute(w, data)
}

// addLink is the fdroidrepo(s):// deep link that adds this repo (with its fingerprint) to an F-Droid client.
func (s *Server) addLink() template.URL {
	addr := s.Env.RepoAddress()
	u, err := url.Parse(addr)
	if err != nil {
		return template.URL(addr)
	}
	scheme := "fdroidrepo"
	if u.Scheme == "https" {
		scheme = "fdroidrepos"
	}
	return template.URL(scheme + "://" + u.Host + u.Path + "?fingerprint=" + s.Signer.Fingerprint())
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
<a href="/stavstore.apk">Download StavStore app</a></p>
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
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = statusTmpl.Execute(w, map[string]any{
		"RepoName": cat.Repo.Name, "Address": s.Env.RepoAddress(), "Fingerprint": s.Signer.Fingerprint(),
		"AddLink": s.addLink(), "Rows": rows, "Now": time.Now().Format(time.RFC3339),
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

// pushRequest is the body of POST /push/register and /push/unregister.
type pushRequest struct {
	Endpoint string `json:"endpoint"`
}

func (s *Server) readPush(w http.ResponseWriter, r *http.Request) (string, bool) {
	if !s.Push.Enabled() {
		http.NotFound(w, r)
		return "", false
	}
	var req pushRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	if err := dec.Decode(&req); err != nil {
		http.Error(w, "bad request body", http.StatusBadRequest)
		return "", false
	}
	if err := s.Push.Validate(req.Endpoint); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return "", false
	}
	return req.Endpoint, true
}

// pushRegister stores a UnifiedPush endpoint (idempotent; refreshes its last-seen time).
func (s *Server) pushRegister(w http.ResponseWriter, r *http.Request) {
	ep, ok := s.readPush(w, r)
	if !ok {
		return
	}
	switch err := s.Store.AddPushEndpoint(ep, push.MaxEndpoints); {
	case errors.Is(err, store.ErrPushFull):
		s.Log.Warn("push: endpoint table full", "max", push.MaxEndpoints)
		http.Error(w, "too many endpoints", http.StatusServiceUnavailable)
	case err != nil:
		s.Log.Error("push: register", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) pushUnregister(w http.ResponseWriter, r *http.Request) {
	ep, ok := s.readPush(w, r)
	if !ok {
		return
	}
	if _, err := s.Store.RemovePushEndpoint(ep); err != nil {
		s.Log.Error("push: unregister", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
