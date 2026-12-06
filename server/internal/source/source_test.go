package source

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"stavstore/server/internal/config"
	"stavstore/server/internal/index"
	"stavstore/server/internal/store"
)

func newFetcher(t *testing.T) *Fetcher {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return NewFetcher(st, "test")
}

func mkApp(t *testing.T, yaml string) *config.App {
	t.Helper()
	c, err := config.ParseCatalog([]byte("apps:\n" + yaml))
	if err != nil {
		t.Fatal(err)
	}
	return &c.Apps[0]
}

func TestAbiOf(t *testing.T) {
	cases := map[string]string{
		"app-arm64-v8a-release.apk":   "arm64-v8a",
		"app-armeabi-v7a-release.apk": "armeabi-v7a",
		"app_x86_64.apk":              "x86_64",
		"app-x86.apk":                 "x86",
		"app-universal-release.apk":   "",
		"app-release.apk":             "",
		"Foo-aarch64.apk":             "arm64-v8a",
		"app-arm64-v8a-universal.apk": "",
	}
	for name, want := range cases {
		if got := abiOf(name); got != want {
			t.Errorf("abiOf(%q)=%q want %q", name, got, want)
		}
	}
}

func TestSelectAssets(t *testing.T) {
	app := mkApp(t, "  - {id: a.b, source: github, url: https://github.com/o/r}\n")
	got := SelectAssets(app, "arm64-v8a", []Asset{
		{Name: "app-x86.apk"}, {Name: "app-universal.apk"}, {Name: "app-arm64-v8a.apk"},
		{Name: "app.aab"}, {Name: "checksums.txt"},
	})
	names := []string{}
	for _, a := range got {
		names = append(names, a.Name)
	}
	if strings.Join(names, ",") != "app-arm64-v8a.apk,app-universal.apk" {
		t.Fatalf("got %v", names)
	}
	app = mkApp(t, "  - {id: a.b, source: github, url: https://github.com/o/r, apkFilter: 'fdroid'}\n")
	got = SelectAssets(app, "arm64-v8a", []Asset{{Name: "app-play.apk"}, {Name: "app-fdroid.apk"}})
	if len(got) != 1 || got[0].Name != "app-fdroid.apk" {
		t.Fatalf("filter: %v", got)
	}
}

func TestCompareVersions(t *testing.T) {
	if CompareVersions("1.10.0", "1.9.9") <= 0 || CompareVersions("2.0", "2.0.1") >= 0 || CompareVersions("1.0", "1.0") != 0 {
		t.Fatal("compare")
	}
}

func TestGitHubConditionalAndPrerelease(t *testing.T) {
	var calls, notModified atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("missing token")
		}
		switch r.URL.Path {
		case "/repos/o/r/releases":
			if r.Header.Get("If-None-Match") == `"v1"` {
				notModified.Add(1)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			fmt.Fprint(w, `[
			 {"tag_name":"v2-beta","prerelease":true,"assets":[{"id":3,"name":"a.apk","browser_download_url":"https://x/b.apk"}]},
			 {"tag_name":"v1","assets":[{"id":1,"name":"a-x86.apk","browser_download_url":"https://x/x86.apk"},
			   {"id":2,"name":"a.apk","size":5,"updated_at":"t","digest":"sha256:`+strings.Repeat("ab", 32)+`","browser_download_url":"https://x/a.apk"}]}]`)
		case "/repos/o/r":
			fmt.Fprint(w, `{"name":"r","description":"desc","html_url":"https://github.com/o/r","has_issues":true,"license":{"spdx_id":"MIT"},"owner":{"login":"o","avatar_url":"https://av"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	gh := &GitHub{F: newFetcher(t), APIBase: srv.URL, Token: "tok"}
	app := mkApp(t, "  - {id: a.b, source: github, url: https://github.com/o/r}\n")
	for i := 0; i < 2; i++ {
		rel, err := gh.Latest(context.Background(), app)
		if err != nil {
			t.Fatal(err)
		}
		if rel.Version != "v1" || len(rel.Assets) != 1 || rel.Assets[0].URL != "https://x/a.apk" {
			t.Fatalf("release %+v", rel)
		}
		if rel.Assets[0].SHA256 != strings.Repeat("ab", 32) || rel.Meta.License != "MIT" || rel.Meta.IssueTracker == "" {
			t.Fatalf("asset/meta %+v %+v", rel.Assets[0], rel.Meta)
		}
	}
	if notModified.Load() != 1 {
		t.Fatalf("expected second releases call to be a 304, got %d", notModified.Load())
	}
	app.Prerelease = true
	rel, err := gh.Latest(context.Background(), app)
	if err != nil || rel.Version != "v2-beta" {
		t.Fatalf("prerelease: %v %+v", err, rel)
	}
}

func TestRateLimitBlocksHost(t *testing.T) {
	var calls atomic.Int32
	reset := time.Now().Add(time.Hour).Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", fmt.Sprint(reset))
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	gh := &GitHub{F: newFetcher(t), APIBase: srv.URL}
	app := mkApp(t, "  - {id: a.b, source: github, url: https://github.com/o/r}\n")
	for i := 0; i < 3; i++ {
		_, err := gh.Latest(context.Background(), app)
		var rl *RateLimitError
		if !errors.As(err, &rl) {
			t.Fatalf("want RateLimitError, got %v", err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("host should be blocked after first 403, got %d calls", calls.Load())
	}
}

func TestForgejoAndGitLab(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v1/repos/o/r/releases":
			if r.Header.Get("Authorization") != "token fj" {
				t.Errorf("forgejo token missing")
			}
			fmt.Fprint(w, `[{"tag_name":"1.2","assets":[{"id":7,"uuid":"u","name":"app-release.apk","browser_download_url":"https://cb/app.apk"}]}]`)
		case "/api/v1/repos/o/r":
			fmt.Fprint(w, `{"name":"r","html_url":"https://cb/o/r"}`)
		case "/api/v4/projects/g%2Fsub%2Fp/releases":
			if r.Header.Get("PRIVATE-TOKEN") != "gl" {
				t.Errorf("gitlab token missing")
			}
			fmt.Fprint(w, `[{"tag_name":"v3","description":"notes [app.apk](/uploads/abc/app-v3.apk)","assets":{"links":[]}}]`)
		case "/api/v4/projects/g%2Fsub%2Fp":
			fmt.Fprint(w, `{"name":"p","web_url":"https://gl/g/sub/p"}`)
		default:
			t.Errorf("unexpected %s", r.URL.EscapedPath())
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	f := newFetcher(t)
	fj := &Forgejo{F: f, Tokens: map[string]string{host: "fj"}, Scheme: "http"}
	rel, err := fj.Latest(context.Background(), mkApp(t, "  - {id: a.b, source: forgejo, url: 'http://"+host+"/o/r'}\n"))
	if err != nil || rel.Assets[0].URL != "https://cb/app.apk" {
		t.Fatalf("forgejo: %v %+v", err, rel)
	}
	gl := &GitLab{F: f, Tokens: map[string]string{host: "gl"}, Scheme: "http"}
	rel, err = gl.Latest(context.Background(), mkApp(t, "  - {id: a.b, source: gitlab, url: 'http://"+host+"/g/sub/p'}\n"))
	if err != nil || rel.Assets[0].URL != "http://"+host+"/g/sub/p/uploads/abc/app-v3.apk" {
		t.Fatalf("gitlab: %v %+v", err, rel)
	}
}

func TestHTMLVersionSort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/dl" {
			fmt.Fprint(w, `<a href="files/app-1.9.apk">old</a> <a href='/files/app-1.10.apk'>new</a> <a href="other.zip">x</a>`)
			return
		}
		w.Header().Set("ETag", `"e"`)
	}))
	defer srv.Close()
	h := &HTML{F: newFetcher(t)}
	rel, err := h.Latest(context.Background(), mkApp(t, "  - {id: a.b, source: html, url: '"+srv.URL+"/dl', versionRegex: 'app-([0-9.]+)\\.apk'}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if rel.Version != "1.10" || rel.Assets[0].URL != srv.URL+"/files/app-1.10.apk" || !strings.Contains(rel.Assets[0].Key, `"e"`) {
		t.Fatalf("got %+v", rel)
	}
}

func TestFDroidVerifiesAndPins(t *testing.T) {
	signer, _, err := index.LoadOrCreateSigner(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	idx := `{"repo":{},"packages":{"other.pkg":{"metadata":{},"versions":{}},
	 "a.b":{"metadata":{"name":{"en-US":"AB"},"license":"GPL-3.0-only","icon":{"en-US":{"name":"/a.b/en-US/icon.png"}}},
	  "versions":{
	   "s1":{"file":{"name":"/a.b_1.apk","sha256":"S1"},"manifest":{"versionName":"1","versionCode":1,"signer":{"sha256":["AA"]}}},
	   "s2":{"file":{"name":"/a.b_2.apk","sha256":"S2"},"manifest":{"versionName":"2","versionCode":2,"nativecode":["x86"]}},
	   "s3":{"file":{"name":"/a.b_3.apk","sha256":"S3"},"releaseChannels":["Beta"],"manifest":{"versionName":"3","versionCode":3}}}}}}`
	entry, _ := index.BuildEntry(1, []byte(idx), 2)
	jar, _ := signer.SignJar(map[string][]byte{"entry.json": entry})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repo/entry.jar":
			w.Write(jar)
		case "/repo/index-v2.json":
			fmt.Fprint(w, idx)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	fd := NewFDroid(newFetcher(t))
	fd.CacheDir = t.TempDir()
	app := mkApp(t, "  - {id: a.b, source: fdroid, url: '"+srv.URL+"/repo'}\n")
	rel, err := fd.Latest(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	if rel.Version != "1" || rel.Assets[0].URL != srv.URL+"/repo/a.b_1.apk" || rel.Assets[0].SHA256 != "s1" ||
		rel.Assets[0].Signer != "aa" || rel.Meta.Name != "AB" || rel.Meta.IconURL != srv.URL+"/repo/a.b/en-US/icon.png" {
		t.Fatalf("got %+v meta %+v", rel.Assets, rel.Meta)
	}
	// Wrong pinned fingerprint must fail.
	app.RepoFingerprint = strings.Repeat("0", 64)
	if _, err := fd.Latest(context.Background(), app); err == nil || !strings.Contains(err.Error(), "does not match pinned") {
		t.Fatalf("expected pin failure, got %v", err)
	}
}

// Brave-style channels: stable releases are named "Release vX", Nightly/Beta are interleaved, and the
// prerelease flag is unreliable. releaseFilter alone decides and the listing asks for 100 releases.
func TestGitHubReleaseFilter(t *testing.T) {
	var page string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/releases":
			page = r.URL.Query().Get("per_page")
			fmt.Fprint(w, `[
			 {"tag_name":"v1.103.7","name":"Nightly v1.103.7","assets":[{"id":1,"name":"BraveMonoarm64.apk","browser_download_url":"https://x/n.apk"}]},
			 {"tag_name":"v1.102.62","name":"Beta v1.102.62","assets":[{"id":2,"name":"BraveMonoarm64.apk","browser_download_url":"https://x/b.apk"}]},
			 {"tag_name":"v1.101.62","name":"Release v1.101.62 (Chromium 159)","prerelease":true,"assets":[
			   {"id":3,"name":"BraveMonoarm64.apk","browser_download_url":"https://x/r.apk"},
			   {"id":4,"name":"Bravearm64Universal.apk","browser_download_url":"https://x/u.apk"}]}]`)
		case "/repos/o/r":
			fmt.Fprint(w, `{"name":"r"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	gh := &GitHub{F: newFetcher(t), APIBase: srv.URL}
	app := mkApp(t, "  - {id: com.brave.browser, source: github, url: https://github.com/o/r, releaseFilter: '^Release v', apkFilter: '^BraveMonoarm64\\.apk$'}\n")
	rel, err := gh.Latest(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	if rel.Version != "v1.101.62" || len(rel.Assets) != 1 || rel.Assets[0].URL != "https://x/r.apk" {
		t.Fatalf("release %+v", rel)
	}
	if page != "100" {
		t.Fatalf("per_page = %q, want 100", page)
	}
	if _, err := config.ParseCatalog([]byte("apps:\n  - {id: a.b, source: html, url: https://x, releaseFilter: x}\n")); err == nil {
		t.Fatal("releaseFilter accepted for html source")
	}
}
