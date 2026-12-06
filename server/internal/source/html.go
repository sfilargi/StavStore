package source

import (
	"context"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"stavstore/server/internal/config"
)

// HTML scrapes a web page for APK links.
type HTML struct{ F *Fetcher }

var hrefRe = regexp.MustCompile(`(?i)(?:href|src|data-href|data-url)\s*=\s*["']([^"'#]+)["']`)
var bareAPKRe = regexp.MustCompile(`https?://[^\s"'<>]+?\.apk\b`)

// Latest implements Source.
func (h *HTML) Latest(ctx context.Context, app *config.App) (*Release, error) {
	body, err := h.F.Get(ctx, app.URL, nil)
	if err != nil {
		return nil, err
	}
	base, _ := url.Parse(app.URL)
	seen := map[string]bool{}
	var links []string
	add := func(raw string) {
		ref, err := url.Parse(strings.TrimSpace(raw))
		if err != nil {
			return
		}
		abs := base.ResolveReference(ref).String()
		if !seen[abs] {
			seen[abs] = true
			links = append(links, abs)
		}
	}
	for _, m := range hrefRe.FindAllStringSubmatch(string(body), -1) {
		add(m[1])
	}
	for _, m := range bareAPKRe.FindAllString(string(body), -1) {
		add(m)
	}
	var assets []Asset
	for _, l := range links {
		u, _ := url.Parse(l)
		assets = append(assets, Asset{Name: path.Base(u.Path), URL: l})
	}
	sel := SelectAssets(app, DefaultABI, assets)
	if re := app.VersionRe(); re != nil {
		ver := func(a Asset) string {
			if m := re.FindStringSubmatch(a.URL); len(m) > 1 {
				return m[1]
			}
			return ""
		}
		sort.SliceStable(sel, func(i, j int) bool { return CompareVersions(ver(sel[i]), ver(sel[j])) > 0 })
	}
	if len(sel) == 0 {
		return nil, ErrNoRelease
	}
	version := ""
	if re := app.VersionRe(); re != nil {
		if m := re.FindStringSubmatch(sel[0].URL); len(m) > 1 {
			version = m[1]
		}
	}
	// Only the top candidate is considered: HTML pages list many unrelated links.
	top := sel[0]
	top.Key = stableKey(ctx, h.F, top.URL)
	return &Release{Version: version, Assets: []Asset{top}}, nil
}

// Direct tracks a fixed APK URL.
type Direct struct{ F *Fetcher }

// Latest implements Source.
func (d *Direct) Latest(ctx context.Context, app *config.App) (*Release, error) {
	u, _ := url.Parse(app.URL)
	return &Release{Assets: []Asset{{Name: path.Base(u.Path), URL: app.URL, Key: stableKey(ctx, d.F, app.URL)}}}, nil
}

// stableKey identifies the current build behind a URL using HEAD validators; when the
// server gives none, the key rotates daily (the pipeline still dedupes by file hash).
func stableKey(ctx context.Context, f *Fetcher, u string) string {
	h, status, err := f.Head(ctx, u, nil)
	if err == nil && status/100 == 2 {
		v := strings.Join([]string{h.Get("ETag"), h.Get("Last-Modified"), h.Get("Content-Length")}, "|")
		if v != "||" {
			return "url:" + u + "|" + v
		}
	}
	return "url:" + u + "|day:" + time.Now().UTC().Format("2006-01-02")
}

var numRe = regexp.MustCompile(`\d+|[^\d]+`)

// CompareVersions compares version strings numerically by segment (1.10 > 1.9).
func CompareVersions(a, b string) int {
	pa, pb := numRe.FindAllString(a, -1), numRe.FindAllString(b, -1)
	for i := 0; i < len(pa) && i < len(pb); i++ {
		na, ea := strconv.ParseInt(pa[i], 10, 64)
		nb, eb := strconv.ParseInt(pb[i], 10, 64)
		switch {
		case ea == nil && eb == nil:
			if na != nb {
				if na > nb {
					return 1
				}
				return -1
			}
		default:
			if c := strings.Compare(pa[i], pb[i]); c != 0 {
				return c
			}
		}
	}
	return len(pa) - len(pb)
}

