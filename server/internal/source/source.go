// Package source discovers the latest release APK for an app from upstream sources.
package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"stavstore/server/internal/config"
	"stavstore/server/internal/store"
)

// Asset is a downloadable APK candidate.
type Asset struct {
	Name   string
	URL    string
	Size   int64
	SHA256 string // expected file hash, when the source provides one
	Signer string // expected signer sha256, when the source provides one (fdroid)
	// Key uniquely identifies this asset build; already-processed keys are skipped.
	Key     string
	Headers http.Header
}

// Release is the newest acceptable upstream release.
type Release struct {
	Version   string
	Changelog string
	Assets    []Asset // ordered by preference
	Meta      store.Meta
}

// ErrNoRelease means the source has no release with a matching APK.
var ErrNoRelease = errors.New("no matching release/APK found")

// RateLimitError is returned when an upstream host throttles us.
type RateLimitError struct {
	Host  string
	Until time.Time
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("rate limited by %s until %s", e.Host, e.Until.Format(time.RFC3339))
}

// Source finds the latest release for an app.
type Source interface {
	Latest(ctx context.Context, app *config.App) (*Release, error)
}

// Registry maps source type names to implementations.
type Registry map[string]Source

// NewRegistry wires all sources to a fetcher.
func NewRegistry(f *Fetcher, env *config.Env) Registry {
	return Registry{
		config.SourceGitHub:  &GitHub{F: f, APIBase: "https://api.github.com", Token: env.GitHubToken},
		config.SourceGitLab:  &GitLab{F: f, Tokens: env.HostTokens},
		config.SourceForgejo: &Forgejo{F: f, Tokens: env.HostTokens},
		config.SourceFDroid:  NewFDroid(f),
		config.SourceHTML:    &HTML{F: f},
		config.SourceDirect:  &Direct{F: f},
		config.SourceLocal:   &Local{Dir: env.DataDir + "/local"},
	}
}

// Fetcher is a polite HTTP client: conditional requests with cached bodies, per-host
// concurrency limits, and rate-limit tracking.
type Fetcher struct {
	Client    *http.Client
	Store     *store.Store
	UserAgent string
	PerHost   int

	mu      sync.Mutex
	sems    map[string]chan struct{}
	blocked map[string]time.Time
}

// NewFetcher creates a fetcher.
func NewFetcher(st *store.Store, ua string) *Fetcher {
	return &Fetcher{
		Client:    &http.Client{Timeout: 10 * time.Minute},
		Store:     st,
		UserAgent: ua,
		PerHost:   2,
		sems:      map[string]chan struct{}{},
		blocked:   map[string]time.Time{},
	}
}

func (f *Fetcher) acquire(ctx context.Context, host string) (func(), error) {
	f.mu.Lock()
	if until, ok := f.blocked[host]; ok {
		if time.Now().Before(until) {
			f.mu.Unlock()
			return nil, &RateLimitError{Host: host, Until: until}
		}
		delete(f.blocked, host)
	}
	sem, ok := f.sems[host]
	if !ok {
		sem = make(chan struct{}, f.PerHost)
		f.sems[host] = sem
	}
	f.mu.Unlock()
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Block marks a host as throttled until t.
func (f *Fetcher) Block(host string, until time.Time) {
	f.mu.Lock()
	f.blocked[host] = until
	f.mu.Unlock()
}

// HTTPError is a non-2xx response.
type HTTPError struct {
	URL    string
	Status int
	Body   string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("GET %s: HTTP %d %s", redact(e.URL), e.Status, strings.TrimSpace(e.Body))
}

func redact(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	p.RawQuery = ""
	return p.String()
}

func (f *Fetcher) do(ctx context.Context, method, u string, hdr http.Header) (*http.Response, func(), error) {
	pu, err := url.Parse(u)
	if err != nil {
		return nil, nil, err
	}
	release, err := f.acquire(ctx, pu.Host)
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		release()
		return nil, nil, err
	}
	for k, vs := range hdr {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("User-Agent", f.UserAgent)
	resp, err := f.Client.Do(req)
	if err != nil {
		release()
		return nil, nil, err
	}
	if rl := f.checkRateLimit(pu.Host, resp); rl != nil {
		resp.Body.Close()
		release()
		return nil, nil, rl
	}
	return resp, release, nil
}

// checkRateLimit inspects throttling responses (GitHub/GitLab/Forgejo headers, 429, Retry-After).
func (f *Fetcher) checkRateLimit(host string, resp *http.Response) error {
	if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusForbidden {
		return nil
	}
	until := time.Time{}
	if ra := resp.Header.Get("Retry-After"); ra != "" {
		var secs int
		if _, err := fmt.Sscanf(ra, "%d", &secs); err == nil {
			until = time.Now().Add(time.Duration(secs) * time.Second)
		}
	}
	remaining := firstHeader(resp.Header, "X-RateLimit-Remaining", "RateLimit-Remaining")
	if until.IsZero() && remaining == "0" {
		reset := firstHeader(resp.Header, "X-RateLimit-Reset", "RateLimit-Reset")
		var ts int64
		if _, err := fmt.Sscanf(reset, "%d", &ts); err == nil && ts > 0 {
			if ts > 1_000_000_000 {
				until = time.Unix(ts, 0)
			} else {
				until = time.Now().Add(time.Duration(ts) * time.Second)
			}
		}
	}
	if until.IsZero() && resp.StatusCode == http.StatusTooManyRequests {
		until = time.Now().Add(15 * time.Minute)
	}
	if until.IsZero() {
		return nil // plain 403 (permissions), not throttling
	}
	until = until.Add(30 * time.Second)
	f.Block(host, until)
	return &RateLimitError{Host: host, Until: until}
}

func firstHeader(h http.Header, keys ...string) string {
	for _, k := range keys {
		if v := h.Get(k); v != "" {
			return v
		}
	}
	return ""
}

// Get performs a conditional GET. Unchanged responses (304) return the cached body and
// do not count against GitHub's rate limit.
func (f *Fetcher) Get(ctx context.Context, u string, hdr http.Header) ([]byte, error) {
	if hdr == nil {
		hdr = http.Header{}
	} else {
		hdr = hdr.Clone()
	}
	cached, err := f.Store.GetCache(u)
	if err != nil {
		return nil, err
	}
	if cached != nil {
		if cached.ETag != "" {
			hdr.Set("If-None-Match", cached.ETag)
		}
		if cached.LastModified != "" {
			hdr.Set("If-Modified-Since", cached.LastModified)
		}
	}
	resp, release, err := f.do(ctx, http.MethodGet, u, hdr)
	if err != nil {
		return nil, err
	}
	defer release()
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified && cached != nil {
		return cached.Body, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		snippet := string(body)
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		return nil, &HTTPError{URL: u, Status: resp.StatusCode, Body: snippet}
	}
	etag, lm := resp.Header.Get("ETag"), resp.Header.Get("Last-Modified")
	if etag != "" || lm != "" {
		if err := f.Store.PutCache(u, store.CacheEntry{ETag: etag, LastModified: lm, Body: body}); err != nil {
			return nil, err
		}
	}
	return body, nil
}

// Head returns response headers for u.
func (f *Fetcher) Head(ctx context.Context, u string, hdr http.Header) (http.Header, int, error) {
	resp, release, err := f.do(ctx, http.MethodHead, u, hdr)
	if err != nil {
		return nil, 0, err
	}
	defer release()
	resp.Body.Close()
	return resp.Header, resp.StatusCode, nil
}

// Download streams u to dst (max 1 GiB).
func (f *Fetcher) Download(ctx context.Context, u string, hdr http.Header, dst string) (int64, error) {
	resp, release, err := f.do(ctx, http.MethodGet, u, hdr)
	if err != nil {
		return 0, err
	}
	defer release()
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return 0, &HTTPError{URL: u, Status: resp.StatusCode}
	}
	out, err := os.Create(dst)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(resp.Body, 1<<30))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return n, err
}

// --- asset selection -------------------------------------------------------

var abiAliases = map[string][]string{
	"arm64-v8a":   {"arm64-v8a", "arm64_v8a", "arm64", "aarch64", "armv8"},
	"armeabi-v7a": {"armeabi-v7a", "armeabi_v7a", "armv7", "arm32", "armeabi"},
	"x86_64":      {"x86_64", "x86-64", "x64", "amd64"},
	"x86":         {"x86", "i686", "i386"},
}

// abiOf returns the ABI a file name targets, or "" if none/universal.
func abiOf(name string) string {
	n := strings.ToLower(name)
	if strings.Contains(n, "universal") {
		return ""
	}
	// Check longest aliases first so "x86_64" is not read as "x86".
	type cand struct{ abi, alias string }
	var all []cand
	for abi, al := range abiAliases {
		for _, a := range al {
			all = append(all, cand{abi, a})
		}
	}
	sort.Slice(all, func(i, j int) bool { return len(all[i].alias) > len(all[j].alias) })
	for _, c := range all {
		idx := strings.Index(n, c.alias)
		for idx >= 0 {
			before := idx == 0 || !isAlnum(n[idx-1])
			end := idx + len(c.alias)
			after := end >= len(n) || !isAlnum(n[end])
			if before && after {
				return c.abi
			}
			next := strings.Index(n[idx+1:], c.alias)
			if next < 0 {
				break
			}
			idx += 1 + next
		}
	}
	return ""
}

func isAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

// SelectAssets filters assets to APKs matching the app filter and orders them:
// preferred ABI first, then universal; other ABIs are dropped.
func SelectAssets(app *config.App, defaultABI string, assets []Asset) []Asset {
	want := app.ABI
	if want == "" {
		want = defaultABI
	}
	var preferred, universal []Asset
	for _, a := range assets {
		// With a filter, the filter alone decides (matched against name or URL);
		// without one, only *.apk file names qualify.
		if f := app.Filter(); f != nil {
			if !f.MatchString(a.Name) && !f.MatchString(a.URL) {
				continue
			}
		} else if !strings.HasSuffix(strings.ToLower(a.Name), ".apk") {
			continue
		}
		switch abiOf(a.Name) {
		case want:
			preferred = append(preferred, a)
		case "":
			universal = append(universal, a)
		}
	}
	return append(preferred, universal...)
}

// DefaultABI is used by SelectAssets callers inside sources; set by the poller.
var DefaultABI = "arm64-v8a"

func ownerRepo(raw string) (host, owner, repo string, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", "", err
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 {
		return "", "", "", fmt.Errorf("url %q must be https://host/owner/repo", raw)
	}
	return u.Host, parts[0], strings.TrimSuffix(parts[1], ".git"), nil
}

// releaseWanted decides whether a forge release qualifies. With releaseFilter set, the filter (matched
// against the release name and the tag) alone decides; otherwise prereleases need prerelease: true.
func releaseWanted(app *config.App, name, tag string, prerelease bool) bool {
	if re := app.ReleaseRe(); re != nil {
		return re.MatchString(name) || re.MatchString(tag)
	}
	return !prerelease || app.Prerelease
}

// releasePage is how many releases to list: more when a releaseFilter has to skip other channels
// (e.g. Brave publishes many Nightly/Beta releases between stable ones).
func releasePage(app *config.App) string {
	if app.ReleaseRe() != nil {
		return "100"
	}
	return "20"
}
