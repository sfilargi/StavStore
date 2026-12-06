package source

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"stavstore/server/internal/config"
	"stavstore/server/internal/store"
)

// Forgejo reads releases from Forgejo/Gitea instances (Codeberg and self-hosted).
type Forgejo struct {
	F      *Fetcher
	Tokens map[string]string // host -> token
	Scheme string            // for tests; default https
}

type fjRelease struct {
	Name       string `json:"name"`
	TagName    string `json:"tag_name"`
	Body       string `json:"body"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		ID   int64  `json:"id"`
		UUID string `json:"uuid"`
		Name string `json:"name"`
		Size int64  `json:"size"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

type fjRepo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Website     string `json:"website"`
	HTMLURL     string `json:"html_url"`
	AvatarURL   string `json:"avatar_url"`
	HasIssues   bool   `json:"has_issues"`
	Owner       struct {
		Login     string `json:"login"`
		AvatarURL string `json:"avatar_url"`
	} `json:"owner"`
}

// Latest implements Source.
func (s *Forgejo) Latest(ctx context.Context, app *config.App) (*Release, error) {
	host, owner, repo, err := ownerRepo(app.URL)
	if err != nil {
		return nil, err
	}
	scheme := s.Scheme
	if scheme == "" {
		scheme = "https"
	}
	hdr := http.Header{}
	hdr.Set("Accept", "application/json")
	if tok := s.Tokens[strings.ToLower(host)]; tok != "" {
		hdr.Set("Authorization", "token "+tok)
	}
	base := fmt.Sprintf("%s://%s/api/v1/repos/%s/%s", scheme, host, owner, repo)
	body, err := s.F.Get(ctx, base+"/releases?limit="+releasePage(app), hdr)
	if err != nil {
		return nil, err
	}
	var rels []fjRelease
	if err := json.Unmarshal(body, &rels); err != nil {
		return nil, fmt.Errorf("forgejo releases: %w", err)
	}
	var meta store.Meta
	if rb, err := s.F.Get(ctx, base, hdr); err == nil {
		var r fjRepo
		if json.Unmarshal(rb, &r) == nil {
			meta = store.Meta{Name: r.Name, Summary: r.Description, WebSite: r.Website, SourceCode: r.HTMLURL,
				Author: r.Owner.Login, IconURL: firstNonEmpty(r.AvatarURL, r.Owner.AvatarURL), Changelog: r.HTMLURL + "/releases"}
			if r.HasIssues {
				meta.IssueTracker = r.HTMLURL + "/issues"
			}
		}
	}
	for _, r := range rels {
		if r.Draft || !releaseWanted(app, r.Name, r.TagName, r.Prerelease) {
			continue
		}
		var assets []Asset
		for _, a := range r.Assets {
			assets = append(assets, Asset{Name: a.Name, URL: a.URL, Size: a.Size, Key: fmt.Sprintf("fj:%s:%d:%s", host, a.ID, a.UUID)})
		}
		if sel := SelectAssets(app, DefaultABI, assets); len(sel) > 0 {
			return &Release{Version: r.TagName, Changelog: r.Body, Assets: sel, Meta: meta}, nil
		}
	}
	return nil, ErrNoRelease
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
