package source

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"stavstore/server/internal/config"
	"stavstore/server/internal/index"
	"stavstore/server/internal/store"
)

// KnownRepoFingerprints pins well-known upstream F-Droid repos (verified 2026-12-05).
var KnownRepoFingerprints = map[string]string{
	"https://f-droid.org/repo":            "43238D512C1E5EB2D6569F4A3AFBF5523418B82E0A3ED1552770ABB9A9C9CCAB",
	"https://apt.izzysoft.de/fdroid/repo": "3BF0D6ABFEAE2F401707B6D966BE743BF0EEE49C2561B9BA39073711F628937A",
}

// FDroid reads apps from F-Droid format repositories (index-v2, signed entry.jar).
type FDroid struct {
	F        *Fetcher
	CacheDir string

	mu     sync.Mutex
	wanted map[string]bool
	repos  map[string]*fdRepoCache
}

type fdRepoCache struct {
	sha  string
	file string
	pkgs map[string]*fdPackage
	// scannedFor is the wanted-set snapshot used when pkgs was built.
	scannedFor map[string]bool
}

type fdFile struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type fdPackage struct {
	Metadata struct {
		Name         map[string]string `json:"name"`
		Summary      map[string]string `json:"summary"`
		Description  map[string]string `json:"description"`
		Icon         map[string]fdFile `json:"icon"`
		License      string            `json:"license"`
		WebSite      string            `json:"webSite"`
		SourceCode   string            `json:"sourceCode"`
		IssueTracker string            `json:"issueTracker"`
		Changelog    string            `json:"changelog"`
		AuthorName   string            `json:"authorName"`
		Categories   []string          `json:"categories"`
	} `json:"metadata"`
	Versions map[string]struct {
		Added           int64             `json:"added"`
		File            fdFile            `json:"file"`
		ReleaseChannels []string          `json:"releaseChannels"`
		WhatsNew        map[string]string `json:"whatsNew"`
		Manifest        struct {
			VersionName string   `json:"versionName"`
			VersionCode int64    `json:"versionCode"`
			NativeCode  []string `json:"nativecode"`
			Signer      struct {
				SHA256 []string `json:"sha256"`
			} `json:"signer"`
		} `json:"manifest"`
	} `json:"versions"`
}

// NewFDroid creates the F-Droid source.
func NewFDroid(f *Fetcher) *FDroid {
	return &FDroid{F: f, repos: map[string]*fdRepoCache{}, wanted: map[string]bool{}}
}

// Want registers the package ids the poller will ask for, so one index scan serves all.
func (s *FDroid) Want(ids []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wanted = map[string]bool{}
	for _, id := range ids {
		s.wanted[id] = true
	}
}

// RepoAddress normalises an F-Droid app/package/repo URL to (repoAddress, fingerprintFromURL).
func RepoAddress(raw string) (string, string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", err
	}
	fp := strings.ToUpper(u.Query().Get("fingerprint"))
	host := strings.ToLower(u.Host)
	switch {
	case host == "f-droid.org" || host == "www.f-droid.org":
		return "https://f-droid.org/repo", fp, nil
	case host == "apt.izzysoft.de" && strings.HasPrefix(u.Path, "/fdroid/index/apk/"):
		return "https://apt.izzysoft.de/fdroid/repo", fp, nil
	}
	u.RawQuery, u.Fragment = "", ""
	return strings.TrimRight(u.String(), "/"), fp, nil
}

func pick(m map[string]string) string {
	for _, k := range []string{"en-US", "en", "en_US", "en-GB"} {
		if v := m[k]; v != "" {
			return v
		}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		return m[keys[0]]
	}
	return ""
}

// Latest implements Source.
func (s *FDroid) Latest(ctx context.Context, app *config.App) (*Release, error) {
	repo, urlFP, err := RepoAddress(app.URL)
	if err != nil {
		return nil, err
	}
	pkg, err := s.lookup(ctx, repo, firstNonEmpty(app.RepoFingerprint, urlFP, KnownRepoFingerprints[repo]), app.ID)
	if err != nil {
		return nil, err
	}
	type cand struct {
		sha string
		vc  int64
	}
	var cs []cand
	for sha, v := range pkg.Versions {
		if len(v.ReleaseChannels) > 0 && !app.Prerelease {
			continue
		}
		cs = append(cs, cand{sha, v.Manifest.VersionCode})
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].vc > cs[j].vc })
	want := firstNonEmpty(app.ABI, DefaultABI)
	md := pkg.Metadata
	meta := store.Meta{
		Name: pick(md.Name), Summary: pick(md.Summary), Description: pick(md.Description), License: md.License,
		WebSite: md.WebSite, SourceCode: md.SourceCode, IssueTracker: md.IssueTracker, Changelog: md.Changelog,
		Author: md.AuthorName, Categories: md.Categories,
	}
	for _, loc := range []string{"en-US", "en"} {
		if ic, ok := md.Icon[loc]; ok {
			meta.IconURL = repo + ic.Name
			break
		}
	}
	if meta.IconURL == "" {
		for _, ic := range md.Icon {
			meta.IconURL = repo + ic.Name
			break
		}
	}
	for _, c := range cs {
		v := pkg.Versions[c.sha]
		if nc := v.Manifest.NativeCode; len(nc) > 0 && !contains(nc, want) {
			continue
		}
		a := Asset{
			Name: filepath.Base(v.File.Name), URL: repo + v.File.Name, Size: v.File.Size,
			SHA256: strings.ToLower(v.File.SHA256), Key: "fd:" + strings.ToLower(v.File.SHA256),
		}
		if len(v.Manifest.Signer.SHA256) > 0 {
			a.Signer = strings.ToLower(v.Manifest.Signer.SHA256[0])
		}
		return &Release{Version: v.Manifest.VersionName, Changelog: pick(v.WhatsNew), Assets: []Asset{a}, Meta: meta}, nil
	}
	return nil, ErrNoRelease
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// lookup returns the package from the repo's (verified) index-v2, refreshing when entry.jar changes.
func (s *FDroid) lookup(ctx context.Context, repo, pinnedFP, id string) (*fdPackage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	jar, err := s.F.Get(ctx, repo+"/entry.jar", nil)
	if err != nil {
		return nil, err
	}
	cert, entryJSON, err := index.VerifyJar(jar, "entry.json")
	if err != nil {
		return nil, fmt.Errorf("upstream entry.jar: %w", err)
	}
	fp := index.CertFingerprint(cert)
	if pinnedFP == "" {
		if pinnedFP, err = s.F.Store.RepoPin(repo); err != nil {
			return nil, err
		}
		if pinnedFP == "" {
			// Trust on first use.
			if err := s.F.Store.SetRepoPin(repo, fp); err != nil {
				return nil, err
			}
			pinnedFP = fp
		}
	}
	if !strings.EqualFold(fp, pinnedFP) {
		return nil, fmt.Errorf("upstream repo %s fingerprint %s does not match pinned %s", repo, fp, pinnedFP)
	}
	var entry struct {
		Index fdFile `json:"index"`
	}
	if err := json.Unmarshal(entryJSON, &entry); err != nil {
		return nil, fmt.Errorf("entry.json: %w", err)
	}
	if entry.Index.Name == "" || entry.Index.SHA256 == "" {
		return nil, errors.New("entry.json lacks index reference")
	}
	rc := s.repos[repo]
	if rc == nil || rc.sha != entry.Index.SHA256 {
		if err := os.MkdirAll(s.CacheDir, 0o755); err != nil {
			return nil, err
		}
		file := filepath.Join(s.CacheDir, fmt.Sprintf("fdroid-%x.json", sha256.Sum256([]byte(repo))))
		// Reuse the on-disk copy (e.g. after a restart) when it still matches entry.json.
		if got, err := fileSHA256(file); err != nil || !strings.EqualFold(got, entry.Index.SHA256) {
			tmp := file + ".part"
			if _, err := s.F.Download(ctx, repo+entry.Index.Name, nil, tmp); err != nil {
				return nil, err
			}
			if got, err := fileSHA256(tmp); err != nil || !strings.EqualFold(got, entry.Index.SHA256) {
				os.Remove(tmp)
				return nil, fmt.Errorf("upstream index-v2 hash mismatch (%v)", err)
			}
			if err := os.Rename(tmp, file); err != nil {
				return nil, err
			}
		}
		rc = &fdRepoCache{sha: entry.Index.SHA256, file: file}
		s.repos[repo] = rc
	}
	if rc.pkgs == nil || (rc.pkgs[id] == nil && !rc.scannedFor[id]) {
		want := map[string]bool{id: true}
		for k := range s.wanted {
			want[k] = true
		}
		pkgs, err := scanPackages(rc.file, want)
		if err != nil {
			return nil, err
		}
		rc.pkgs, rc.scannedFor = pkgs, want
	}
	p := rc.pkgs[id]
	if p == nil {
		return nil, fmt.Errorf("package %s not in %s", id, repo)
	}
	return p, nil
}

// scanPackages streams index-v2.json and decodes only the wanted packages.
func scanPackages(file string, want map[string]bool) (map[string]*fdPackage, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	out := map[string]*fdPackage{}
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("index-v2: expected object")
	}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if kt != "packages" {
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return nil, err
			}
			continue
		}
		if t, err := dec.Token(); err != nil || t != json.Delim('{') {
			return nil, errors.New("index-v2: packages not an object")
		}
		for dec.More() {
			pt, err := dec.Token()
			if err != nil {
				return nil, err
			}
			name, _ := pt.(string)
			if want[name] {
				var p fdPackage
				if err := dec.Decode(&p); err != nil {
					return nil, fmt.Errorf("index-v2 %s: %w", name, err)
				}
				out[name] = &p
			} else {
				var skip json.RawMessage
				if err := dec.Decode(&skip); err != nil {
					return nil, err
				}
			}
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
