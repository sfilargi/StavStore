// Package index builds and signs F-Droid repository indexes (v1 and v2).
package index

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"stavstore/server/internal/store"
)

// IndexVersion is the F-Droid metadata version advertised in the indexes.
const IndexVersion = 20002

const locale = "en-US"

// Repo describes the repository.
type Repo struct {
	Name        string
	Description string
	Address     string
	Timestamp   int64 // ms
	IconName    string
}

// App is one package with its published versions (newest first).
type App struct {
	PackageName  string
	Name         string
	Summary      string
	Description  string
	License      string
	Author       string
	WebSite      string
	SourceCode   string
	IssueTracker string
	Changelog    string
	Categories   []string
	Icon         string // file name inside repo/icons/
	IconSHA256   string
	IconSize     int64
	Added        int64 // ms
	LastUpdated  int64 // ms
	Versions     []store.Version
}

// BuildV1 renders index-v1.json.
func BuildV1(r Repo, apps []App) ([]byte, error) {
	type v1App struct {
		PackageName          string                       `json:"packageName"`
		Name                 string                       `json:"name,omitempty"`
		Summary              string                       `json:"summary,omitempty"`
		Description          string                       `json:"description,omitempty"`
		License              string                       `json:"license,omitempty"`
		AuthorName           string                       `json:"authorName,omitempty"`
		WebSite              string                       `json:"webSite,omitempty"`
		SourceCode           string                       `json:"sourceCode,omitempty"`
		IssueTracker         string                       `json:"issueTracker,omitempty"`
		Changelog            string                       `json:"changelog,omitempty"`
		Categories           []string                     `json:"categories"`
		Icon                 string                       `json:"icon,omitempty"`
		Added                int64                        `json:"added"`
		LastUpdated          int64                        `json:"lastUpdated"`
		SuggestedVersionCode string                       `json:"suggestedVersionCode,omitempty"`
		SuggestedVersionName string                       `json:"suggestedVersionName,omitempty"`
		Localized            map[string]map[string]string `json:"localized,omitempty"`
	}
	type v1Pkg struct {
		Added        int64    `json:"added"`
		APKName      string   `json:"apkName"`
		Hash         string   `json:"hash"`
		HashType     string   `json:"hashType"`
		MinSDK       int      `json:"minSdkVersion"`
		TargetSDK    int      `json:"targetSdkVersion"`
		MaxSDK       int      `json:"maxSdkVersion,omitempty"`
		PackageName  string   `json:"packageName"`
		Signer       string   `json:"signer"`
		Size         int64    `json:"size"`
		UsesPerm     [][]any  `json:"uses-permission,omitempty"`
		UsesPerm23   [][]any  `json:"uses-permission-sdk-23,omitempty"`
		Features     []string `json:"features,omitempty"`
		NativeCode   []string `json:"nativecode,omitempty"`
		VersionCode  int64    `json:"versionCode"`
		VersionName  string   `json:"versionName"`
	}
	type v1Repo struct {
		Timestamp   int64  `json:"timestamp"`
		Version     int    `json:"version"`
		Name        string `json:"name"`
		Icon        string `json:"icon"`
		Address     string `json:"address"`
		Description string `json:"description"`
	}
	out := struct {
		Repo     v1Repo             `json:"repo"`
		Requests map[string][]any   `json:"requests"`
		Apps     []v1App            `json:"apps"`
		Packages map[string][]v1Pkg `json:"packages"`
	}{
		Repo:     v1Repo{r.Timestamp, IndexVersion, r.Name, r.IconName, r.Address, r.Description},
		Requests: map[string][]any{"install": {}, "uninstall": {}},
		Apps:     []v1App{},
		Packages: map[string][]v1Pkg{},
	}
	for _, a := range apps {
		if len(a.Versions) == 0 {
			continue
		}
		latest := a.Versions[0]
		app := v1App{
			PackageName: a.PackageName, Name: a.Name, Summary: a.Summary, Description: a.Description,
			License: a.License, AuthorName: a.Author, WebSite: a.WebSite, SourceCode: a.SourceCode,
			IssueTracker: a.IssueTracker, Changelog: a.Changelog, Categories: nonNil(a.Categories),
			Icon: a.Icon, Added: a.Added, LastUpdated: a.LastUpdated,
			SuggestedVersionCode: fmt.Sprint(latest.VersionCode), SuggestedVersionName: latest.VersionName,
		}
		if latest.Changelog != "" {
			app.Localized = map[string]map[string]string{locale: {"whatsNew": latest.Changelog}}
		}
		out.Apps = append(out.Apps, app)
		var pkgs []v1Pkg
		for _, v := range a.Versions {
			p := v1Pkg{
				Added: v.Added, APKName: v.APKName, Hash: v.SHA256, HashType: "sha256",
				MinSDK: v.MinSDK, TargetSDK: v.TargetSDK, MaxSDK: v.MaxSDK, PackageName: a.PackageName,
				Signer: v.Signer, Size: v.Size, Features: v.Features, NativeCode: v.NativeCode,
				VersionCode: v.VersionCode, VersionName: v.VersionName,
			}
			for _, perm := range v.Permissions {
				var max any
				if perm.MaxSDK > 0 {
					max = perm.MaxSDK
				}
				if perm.SDK23 {
					p.UsesPerm23 = append(p.UsesPerm23, []any{perm.Name, max})
				} else {
					p.UsesPerm = append(p.UsesPerm, []any{perm.Name, max})
				}
			}
			pkgs = append(pkgs, p)
		}
		out.Packages[a.PackageName] = pkgs
	}
	sort.Slice(out.Apps, func(i, j int) bool { return out.Apps[i].PackageName < out.Apps[j].PackageName })
	return json.MarshalIndent(out, "", "  ")
}

type fileV2 struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256,omitempty"`
	Size   int64  `json:"size,omitempty"`
}

type loc map[string]string

func l(s string) loc {
	if s == "" {
		return nil
	}
	return loc{locale: s}
}

// BuildV2 renders index-v2.json.
func BuildV2(r Repo, apps []App, repoIcon *fileV2) ([]byte, error) {
	type perm struct {
		Name   string `json:"name"`
		MaxSDK int    `json:"maxSdkVersion,omitempty"`
	}
	type feature struct {
		Name string `json:"name"`
	}
	type manifest struct {
		VersionName string `json:"versionName"`
		VersionCode int64  `json:"versionCode"`
		UsesSdk     struct {
			Min    int `json:"minSdkVersion"`
			Target int `json:"targetSdkVersion"`
		} `json:"usesSdk"`
		MaxSdkVersion int                 `json:"maxSdkVersion,omitempty"`
		Signer        map[string][]string `json:"signer"`
		UsesPerm      []perm              `json:"usesPermission,omitempty"`
		UsesPerm23    []perm              `json:"usesPermissionSdk23,omitempty"`
		NativeCode    []string            `json:"nativecode,omitempty"`
		Features      []feature           `json:"features,omitempty"`
	}
	type version struct {
		Added    int64    `json:"added"`
		File     fileV2   `json:"file"`
		Manifest manifest `json:"manifest"`
		WhatsNew loc      `json:"whatsNew,omitempty"`
	}
	type metadata struct {
		Added        int64             `json:"added"`
		LastUpdated  int64             `json:"lastUpdated"`
		Name         loc               `json:"name,omitempty"`
		Summary      loc               `json:"summary,omitempty"`
		Description  loc               `json:"description,omitempty"`
		Icon         map[string]fileV2 `json:"icon,omitempty"`
		License      string            `json:"license,omitempty"`
		AuthorName   string            `json:"authorName,omitempty"`
		WebSite      string            `json:"webSite,omitempty"`
		SourceCode   string            `json:"sourceCode,omitempty"`
		IssueTracker string            `json:"issueTracker,omitempty"`
		Changelog    string            `json:"changelog,omitempty"`
		Categories   []string          `json:"categories,omitempty"`
	}
	type pkg struct {
		Metadata metadata           `json:"metadata"`
		Versions map[string]version `json:"versions"`
	}
	type repo struct {
		Name         loc                       `json:"name"`
		Description  loc                       `json:"description"`
		Icon         map[string]fileV2         `json:"icon,omitempty"`
		Address      string                    `json:"address"`
		Timestamp    int64                     `json:"timestamp"`
		AntiFeatures map[string]any            `json:"antiFeatures"`
		Categories   map[string]map[string]loc `json:"categories"`
	}
	rp := repo{
		Name: l(r.Name), Description: l(r.Description), Address: r.Address, Timestamp: r.Timestamp,
		AntiFeatures: map[string]any{}, Categories: map[string]map[string]loc{},
	}
	if repoIcon != nil {
		rp.Icon = map[string]fileV2{locale: *repoIcon}
	}
	pkgs := map[string]pkg{}
	for _, a := range apps {
		if len(a.Versions) == 0 {
			continue
		}
		md := metadata{
			Added: a.Added, LastUpdated: a.LastUpdated, Name: l(a.Name), Summary: l(a.Summary),
			Description: l(a.Description), License: a.License, AuthorName: a.Author, WebSite: a.WebSite,
			SourceCode: a.SourceCode, IssueTracker: a.IssueTracker, Changelog: a.Changelog, Categories: a.Categories,
		}
		for _, c := range a.Categories {
			rp.Categories[c] = map[string]loc{"name": l(c)}
		}
		if a.Icon != "" {
			md.Icon = map[string]fileV2{locale: {Name: "/icons/" + a.Icon, SHA256: a.IconSHA256, Size: a.IconSize}}
		}
		vs := map[string]version{}
		for _, v := range a.Versions {
			m := manifest{VersionName: v.VersionName, VersionCode: v.VersionCode, MaxSdkVersion: v.MaxSDK,
				Signer: map[string][]string{"sha256": {v.Signer}}, NativeCode: v.NativeCode}
			m.UsesSdk.Min, m.UsesSdk.Target = v.MinSDK, v.TargetSDK
			for _, p := range v.Permissions {
				if p.SDK23 {
					m.UsesPerm23 = append(m.UsesPerm23, perm{p.Name, p.MaxSDK})
				} else {
					m.UsesPerm = append(m.UsesPerm, perm{p.Name, p.MaxSDK})
				}
			}
			for _, f := range v.Features {
				m.Features = append(m.Features, feature{f})
			}
			vs[v.SHA256] = version{
				Added: v.Added, File: fileV2{Name: "/" + v.APKName, SHA256: v.SHA256, Size: v.Size},
				Manifest: m, WhatsNew: l(v.Changelog),
			}
		}
		pkgs[a.PackageName] = pkg{Metadata: md, Versions: vs}
	}
	return json.Marshal(struct {
		Repo     repo           `json:"repo"`
		Packages map[string]pkg `json:"packages"`
	}{rp, pkgs})
}

// BuildEntry renders entry.json pointing at index-v2.json.
func BuildEntry(timestamp int64, indexV2 []byte, numPackages int) ([]byte, error) {
	sum := sha256.Sum256(indexV2)
	return json.Marshal(map[string]any{
		"timestamp": timestamp,
		"version":   IndexVersion,
		"index": map[string]any{
			"name": "/index-v2.json", "sha256": hex.EncodeToString(sum[:]),
			"size": len(indexV2), "numPackages": numPackages,
		},
		"diffs": map[string]any{},
	})
}

// Publish builds all index files and writes them atomically into repoDir.
func Publish(repoDir string, s *Signer, r Repo, apps []App) error {
	if r.Timestamp == 0 {
		r.Timestamp = time.Now().UnixMilli()
	}
	var repoIcon *fileV2
	if b, err := os.ReadFile(filepath.Join(repoDir, "icons", "icon.png")); err == nil {
		sum := sha256.Sum256(b)
		r.IconName = "icon.png"
		repoIcon = &fileV2{Name: "/icons/icon.png", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(b))}
	}
	v1, err := BuildV1(r, apps)
	if err != nil {
		return err
	}
	v1jar, err := s.SignJar(map[string][]byte{"index-v1.json": v1})
	if err != nil {
		return err
	}
	v2, err := BuildV2(r, apps, repoIcon)
	if err != nil {
		return err
	}
	n := 0
	for _, a := range apps {
		if len(a.Versions) > 0 {
			n++
		}
	}
	entry, err := BuildEntry(r.Timestamp, v2, n)
	if err != nil {
		return err
	}
	entryJar, err := s.SignJar(map[string][]byte{"entry.json": entry})
	if err != nil {
		return err
	}
	// index-v2.json first so entry.jar never points at a missing/old file.
	for _, f := range []struct {
		name string
		b    []byte
	}{{"index-v2.json", v2}, {"index-v1.json", v1}, {"index-v1.jar", v1jar}, {"entry.json", entry}, {"entry.jar", entryJar}} {
		if err := WriteAtomic(filepath.Join(repoDir, f.name), f.b); err != nil {
			return err
		}
	}
	return nil
}

// WriteAtomic writes b to path via a temp file + rename.
func WriteAtomic(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
