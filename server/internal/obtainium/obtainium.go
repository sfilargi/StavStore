// Package obtainium converts an Obtainium export into catalog entries.
package obtainium

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"stavstore/server/internal/config"
)

type exportFile struct {
	Apps []struct {
		ID                 string `json:"id"`
		URL                string `json:"url"`
		Name               string `json:"name"`
		Author             string `json:"author"`
		OverrideSource     string `json:"overrideSource"`
		AdditionalSettings string `json:"additionalSettings"`
	} `json:"apps"`
}

// Skipped describes an app that could not be mapped automatically.
type Skipped struct {
	ID, URL, Reason string
}

// Convert maps Obtainium apps to catalog apps. Unmappable apps are returned in skipped.
func Convert(b []byte) (apps []config.App, skipped []Skipped, err error) {
	// Current schema is {schemaVersion, apps:[...]} ; legacy exports are {apps:[...]} or a bare list.
	var ex exportFile
	if err := json.Unmarshal(b, &ex); err != nil {
		if lerr := json.Unmarshal(b, &ex.Apps); lerr != nil {
			return nil, nil, fmt.Errorf("parse Obtainium export: %w", err)
		}
	}
	for _, a := range ex.Apps {
		var add map[string]any
		_ = json.Unmarshal([]byte(a.AdditionalSettings), &add)
		src, reason := sourceFor(a.URL, a.OverrideSource)
		if src == "" {
			skipped = append(skipped, Skipped{a.ID, a.URL, reason})
			continue
		}
		app := config.App{ID: a.ID, Source: src, URL: a.URL, Name: a.Name, Author: a.Author}
		if v, ok := add["apkFilterRegEx"].(string); ok && v != "" {
			if inv, _ := add["invertAPKFilter"].(bool); inv {
				skipped = append(skipped, Skipped{a.ID, a.URL, "inverted apkFilterRegEx is not supported; add manually"})
				continue
			}
			app.APKFilter = v
		}
		if v, ok := add["includePrereleases"].(bool); ok {
			app.Prerelease = v
		}
		if src == config.SourceHTML {
			if v, ok := add["customLinkFilterRegex"].(string); ok && v != "" && app.APKFilter == "" {
				app.APKFilter = v
			}
			if v, ok := add["versionExtractionRegEx"].(string); ok && v != "" {
				app.VersionRegex = v
			}
		}
		apps = append(apps, app)
	}
	return apps, skipped, nil
}

func sourceFor(raw, override string) (string, string) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", "invalid URL"
	}
	host := strings.ToLower(strings.TrimPrefix(u.Host, "www."))
	switch strings.ToLower(override) {
	case "github":
		return config.SourceGitHub, ""
	case "gitlab":
		return config.SourceGitLab, ""
	case "codeberg", "forgejo", "gitea":
		return config.SourceForgejo, ""
	case "fdroid", "fdroidrepo", "izzyondroid":
		return config.SourceFDroid, ""
	case "html":
		return config.SourceHTML, ""
	case "directapklink":
		return config.SourceDirect, ""
	}
	switch {
	case host == "github.com":
		return config.SourceGitHub, ""
	case host == "gitlab.com" || strings.HasPrefix(host, "gitlab."):
		return config.SourceGitLab, ""
	case host == "codeberg.org" || strings.Contains(host, "forgejo") || strings.Contains(host, "gitea"):
		return config.SourceForgejo, ""
	case host == "f-droid.org" || host == "apt.izzysoft.de":
		return config.SourceFDroid, ""
	case strings.HasSuffix(strings.ToLower(u.Path), ".apk"):
		return config.SourceDirect, ""
	}
	return "", fmt.Sprintf("unsupported host %s (Play/APKMirror/etc. are not supported); add as html source manually if appropriate", host)
}
