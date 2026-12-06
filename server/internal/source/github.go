package source

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"stavstore/server/internal/config"
	"stavstore/server/internal/store"
)

// GitHub reads GitHub Releases via the REST API.
type GitHub struct {
	F       *Fetcher
	APIBase string
	Token   string
}

type ghAsset struct {
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	URL         string `json:"browser_download_url"`
	ID          int64  `json:"id"`
	UpdatedAt   string `json:"updated_at"`
	Digest      string `json:"digest"` // "sha256:<hex>" on newer GitHub API responses
	ContentType string `json:"content_type"`
}

type ghRelease struct {
	TagName    string    `json:"tag_name"`
	Name       string    `json:"name"`
	Body       string    `json:"body"`
	Draft      bool      `json:"draft"`
	Prerelease bool      `json:"prerelease"`
	Assets     []ghAsset `json:"assets"`
}

type ghRepo struct {
	Description string `json:"description"`
	Homepage    string `json:"homepage"`
	HTMLURL     string `json:"html_url"`
	Name        string `json:"name"`
	Owner       struct {
		Login     string `json:"login"`
		AvatarURL string `json:"avatar_url"`
	} `json:"owner"`
	License *struct {
		SPDX string `json:"spdx_id"`
	} `json:"license"`
	HasIssues bool `json:"has_issues"`
}

func (g *GitHub) headers() http.Header {
	h := http.Header{}
	h.Set("Accept", "application/vnd.github+json")
	h.Set("X-GitHub-Api-Version", "2022-11-28")
	if g.Token != "" {
		h.Set("Authorization", "Bearer "+g.Token)
	}
	return h
}

// Latest implements Source.
func (g *GitHub) Latest(ctx context.Context, app *config.App) (*Release, error) {
	_, owner, repo, err := ownerRepo(app.URL)
	if err != nil {
		return nil, err
	}
	base := fmt.Sprintf("%s/repos/%s/%s", g.APIBase, owner, repo)
	body, err := g.F.Get(ctx, base+"/releases?per_page="+releasePage(app), g.headers())
	if err != nil {
		return nil, err
	}
	var rels []ghRelease
	if err := json.Unmarshal(body, &rels); err != nil {
		return nil, fmt.Errorf("github releases: %w", err)
	}
	var meta store.Meta
	if rb, err := g.F.Get(ctx, base, g.headers()); err == nil {
		var r ghRepo
		if json.Unmarshal(rb, &r) == nil {
			meta = store.Meta{
				Name: r.Name, Summary: r.Description, WebSite: r.Homepage, SourceCode: r.HTMLURL,
				Author: r.Owner.Login, IconURL: r.Owner.AvatarURL, Changelog: r.HTMLURL + "/releases",
			}
			if r.HasIssues {
				meta.IssueTracker = r.HTMLURL + "/issues"
			}
			if r.License != nil && r.License.SPDX != "NOASSERTION" {
				meta.License = r.License.SPDX
			}
		}
	}
	for _, r := range rels {
		if r.Draft || !releaseWanted(app, r.Name, r.TagName, r.Prerelease) {
			continue
		}
		var assets []Asset
		for _, a := range r.Assets {
			as := Asset{Name: a.Name, URL: a.URL, Size: a.Size, Key: fmt.Sprintf("gh:%d:%s", a.ID, a.UpdatedAt)}
			if len(a.Digest) == 7+64 && a.Digest[:7] == "sha256:" {
				as.SHA256 = a.Digest[7:]
			}
			assets = append(assets, as)
		}
		sel := SelectAssets(app, DefaultABI, assets)
		if len(sel) == 0 {
			continue
		}
		v := r.TagName
		return &Release{Version: v, Changelog: r.Body, Assets: sel, Meta: meta}, nil
	}
	return nil, ErrNoRelease
}
