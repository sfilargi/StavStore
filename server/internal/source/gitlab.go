package source

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"stavstore/server/internal/config"
	"stavstore/server/internal/store"
)

// GitLab reads releases from gitlab.com or self-hosted GitLab.
type GitLab struct {
	F      *Fetcher
	Tokens map[string]string
	Scheme string // for tests; default https
}

type glRelease struct {
	Name            string `json:"name"`
	TagName         string `json:"tag_name"`
	Description     string `json:"description"`
	UpcomingRelease bool   `json:"upcoming_release"`
	Assets          struct {
		Links []struct {
			ID             int64  `json:"id"`
			Name           string `json:"name"`
			URL            string `json:"url"`
			DirectAssetURL string `json:"direct_asset_url"`
		} `json:"links"`
	} `json:"assets"`
}

type glProject struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	WebURL      string `json:"web_url"`
	AvatarURL   string `json:"avatar_url"`
	Namespace   struct {
		Name string `json:"name"`
	} `json:"namespace"`
	License *struct {
		Key string `json:"key"`
	} `json:"license"`
}

// uploadLinkRe matches markdown links to project uploads in release notes.
var uploadLinkRe = regexp.MustCompile(`\[([^\]]+)\]\(((?:https?://[^)\s]+)?/uploads/[^)\s]+)\)`)

// Latest implements Source.
func (s *GitLab) Latest(ctx context.Context, app *config.App) (*Release, error) {
	u, err := url.Parse(app.URL)
	if err != nil {
		return nil, err
	}
	scheme := s.Scheme
	if scheme == "" {
		scheme = "https"
	}
	path := strings.Trim(strings.Split(u.Path, "/-/")[0], "/")
	if strings.Count(path, "/") < 1 {
		return nil, fmt.Errorf("gitlab url must be https://host/group/project")
	}
	hdr := http.Header{}
	if tok := s.Tokens[strings.ToLower(u.Host)]; tok != "" {
		hdr.Set("PRIVATE-TOKEN", tok)
	}
	base := fmt.Sprintf("%s://%s/api/v4/projects/%s", scheme, u.Host, url.PathEscape(path))
	body, err := s.F.Get(ctx, base+"/releases?per_page="+releasePage(app), hdr)
	if err != nil {
		return nil, err
	}
	var rels []glRelease
	if err := json.Unmarshal(body, &rels); err != nil {
		return nil, fmt.Errorf("gitlab releases: %w", err)
	}
	projectURL := fmt.Sprintf("%s://%s/%s", scheme, u.Host, path)
	var meta store.Meta
	if pb, err := s.F.Get(ctx, base+"?license=true", hdr); err == nil {
		var p glProject
		if json.Unmarshal(pb, &p) == nil {
			meta = store.Meta{Name: p.Name, Summary: p.Description, SourceCode: p.WebURL, Author: p.Namespace.Name,
				IconURL: p.AvatarURL, IssueTracker: p.WebURL + "/-/issues", Changelog: p.WebURL + "/-/releases"}
			if p.License != nil {
				meta.License = p.License.Key
			}
		}
	}
	for _, r := range rels {
		if !releaseWanted(app, r.Name, r.TagName, r.UpcomingRelease) {
			continue
		}
		var assets []Asset
		for _, l := range r.Assets.Links {
			link := firstNonEmpty(l.DirectAssetURL, l.URL)
			name := l.Name
			if !strings.HasSuffix(strings.ToLower(name), ".apk") {
				name = link[strings.LastIndex(link, "/")+1:]
			}
			assets = append(assets, Asset{Name: name, URL: link, Key: fmt.Sprintf("gl:%s:%s:%d:%s", u.Host, r.TagName, l.ID, link)})
		}
		for _, m := range uploadLinkRe.FindAllStringSubmatch(r.Description, -1) {
			link := m[2]
			if strings.HasPrefix(link, "/") {
				link = projectURL + link
			}
			name := link[strings.LastIndex(link, "/")+1:]
			assets = append(assets, Asset{Name: name, URL: link, Key: "gl:" + link})
		}
		if sel := SelectAssets(app, DefaultABI, assets); len(sel) > 0 {
			return &Release{Version: r.TagName, Changelog: r.Description, Assets: sel, Meta: meta}, nil
		}
	}
	return nil, ErrNoRelease
}
