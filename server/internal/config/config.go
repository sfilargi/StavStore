// Package config loads the curated catalog (apps.yaml) and the runtime environment.
package config

import (
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Source types supported by the poller.
const (
	SourceGitHub  = "github"
	SourceGitLab  = "gitlab"
	SourceForgejo = "forgejo"
	SourceFDroid  = "fdroid"
	SourceHTML    = "html"
	SourceDirect  = "direct"
	SourceLocal   = "local"
)

var validSources = map[string]bool{
	SourceGitHub: true, SourceGitLab: true, SourceForgejo: true, SourceFDroid: true,
	SourceHTML: true, SourceDirect: true, SourceLocal: true,
}

// App is one curated catalog entry.
type App struct {
	// ID is the Android package name. The downloaded APK must match it.
	ID     string `yaml:"id"`
	Source string `yaml:"source"`
	// URL meaning depends on Source: repo page (github/gitlab/forgejo), F-Droid repo
	// address or package page (fdroid), HTML page (html), APK URL (direct), unused (local).
	URL string `yaml:"url"`
	// APKFilter is a regex matched against the asset file name (or full link for html).
	APKFilter string `yaml:"apkFilter,omitempty"`
	// VersionRegex (html only): first capture group extracts a sortable version from links.
	VersionRegex string `yaml:"versionRegex,omitempty"`
	// ReleaseFilter (github/gitlab/forgejo): regex matched against the release name and tag. When set it
	// alone decides which releases qualify; the upstream prerelease flag is ignored.
	ReleaseFilter string `yaml:"releaseFilter,omitempty"`
	// ABI preferred when a release ships per-ABI APKs. Defaults to env DEFAULT_ABI.
	ABI        string `yaml:"abi,omitempty"`
	Prerelease bool   `yaml:"prerelease,omitempty"`
	// Signer is the lowercase SHA-256 of the APK signing certificate. Empty = trust on first use.
	Signer string `yaml:"signer,omitempty"`
	// RepoFingerprint (fdroid only): SHA-256 of the upstream repo's index signing cert.
	RepoFingerprint string `yaml:"repoFingerprint,omitempty"`
	AllowDowngrade  bool   `yaml:"allowDowngrade,omitempty"`
	Disabled        bool   `yaml:"disabled,omitempty"`

	// Metadata overrides.
	Name        string   `yaml:"name,omitempty"`
	Summary     string   `yaml:"summary,omitempty"`
	Description string   `yaml:"description,omitempty"`
	Icon        string   `yaml:"icon,omitempty"`
	License     string   `yaml:"license,omitempty"`
	Author      string   `yaml:"author,omitempty"`
	Categories  []string `yaml:"categories,omitempty"`
	WebSite     string   `yaml:"website,omitempty"`

	filter  *regexp.Regexp
	version *regexp.Regexp
	release *regexp.Regexp
}

// ReleaseRe returns the compiled ReleaseFilter (nil when unset).
func (a *App) ReleaseRe() *regexp.Regexp { return a.release }

// Filter returns the compiled APKFilter (nil when unset).
func (a *App) Filter() *regexp.Regexp { return a.filter }

// VersionRe returns the compiled VersionRegex (nil when unset).
func (a *App) VersionRe() *regexp.Regexp { return a.version }

// RepoMeta describes the published F-Droid repo.
type RepoMeta struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

// Catalog is the parsed apps.yaml.
type Catalog struct {
	Repo RepoMeta `yaml:"repo"`
	Apps []App    `yaml:"apps"`
}

var packageRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)+$`)
var hex64Re = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// LoadCatalog reads and validates apps.yaml.
func LoadCatalog(path string) (*Catalog, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseCatalog(b)
}

// ParseCatalog parses and validates catalog YAML.
func ParseCatalog(b []byte) (*Catalog, error) {
	var c Catalog
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse catalog: %w", err)
	}
	if c.Repo.Name == "" {
		c.Repo.Name = "StavStore"
	}
	if c.Repo.Description == "" {
		c.Repo.Description = "Self-hosted curated app repository."
	}
	seen := map[string]bool{}
	for i := range c.Apps {
		a := &c.Apps[i]
		if err := a.validate(); err != nil {
			return nil, fmt.Errorf("app #%d (%s): %w", i+1, a.ID, err)
		}
		if seen[a.ID] {
			return nil, fmt.Errorf("duplicate app id %q", a.ID)
		}
		seen[a.ID] = true
	}
	return &c, nil
}

func (a *App) validate() error {
	if !packageRe.MatchString(a.ID) {
		return fmt.Errorf("invalid package id %q", a.ID)
	}
	if !validSources[a.Source] {
		return fmt.Errorf("unknown source %q", a.Source)
	}
	if a.Source != SourceLocal {
		u, err := url.Parse(a.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("invalid url %q", a.URL)
		}
	}
	a.Signer = strings.ToLower(strings.ReplaceAll(a.Signer, ":", ""))
	if a.Signer != "" && !hex64Re.MatchString(a.Signer) {
		return fmt.Errorf("signer must be 64 hex chars (sha256 of signing cert)")
	}
	a.RepoFingerprint = strings.ToUpper(strings.ReplaceAll(a.RepoFingerprint, ":", ""))
	if a.RepoFingerprint != "" && !hex64Re.MatchString(a.RepoFingerprint) {
		return fmt.Errorf("repoFingerprint must be 64 hex chars")
	}
	var err error
	if a.APKFilter != "" {
		if a.filter, err = regexp.Compile(a.APKFilter); err != nil {
			return fmt.Errorf("apkFilter: %w", err)
		}
	}
	if a.ReleaseFilter != "" {
		switch a.Source {
		case "github", "gitlab", "forgejo":
		default:
			return fmt.Errorf("releaseFilter is only supported for github, gitlab and forgejo sources")
		}
		if a.release, err = regexp.Compile(a.ReleaseFilter); err != nil {
			return fmt.Errorf("releaseFilter: %w", err)
		}
	}
	if a.VersionRegex != "" {
		if a.version, err = regexp.Compile(a.VersionRegex); err != nil {
			return fmt.Errorf("versionRegex: %w", err)
		}
		if a.version.NumSubexp() < 1 {
			return fmt.Errorf("versionRegex needs a capture group")
		}
	}
	return nil
}

// Env is the runtime configuration from environment variables.
type Env struct {
	DataDir      string
	CatalogFile  string
	Listen       string
	PublicURL    string // e.g. http://192.168.1.10:8080 ; used for repo address in the index
	GitHubToken  string
	HostTokens   map[string]string // host -> token for gitlab/forgejo instances
	RepoUser     string
	RepoPass     string
	PollInterval time.Duration
	KeepVersions int
	DefaultABI   string
	UserAgent    string
	// PushHosts are the hosts whose https URLs the app may register as UnifiedPush endpoints
	// (PUSH_HOSTS, comma-separated, default ntfy.lan.stavros.fi; "off" disables push).
	PushHosts []string
}

// LoadEnv reads configuration from the environment with defaults.
func LoadEnv() (*Env, error) {
	e := &Env{
		DataDir:     getenv("DATA_DIR", "/data"),
		CatalogFile: getenv("CATALOG_FILE", "/catalog/apps.yaml"),
		Listen:      getenv("LISTEN", ":8080"),
		PublicURL:   strings.TrimRight(getenv("PUBLIC_URL", "http://localhost:8080"), "/"),
		GitHubToken: os.Getenv("GITHUB_TOKEN"),
		RepoUser:    os.Getenv("REPO_USER"),
		RepoPass:    os.Getenv("REPO_PASS"),
		DefaultABI:  getenv("DEFAULT_ABI", "arm64-v8a"),
		UserAgent:   getenv("USER_AGENT", "StavStore/1.0 (self-hosted catalog)"),
		HostTokens:  map[string]string{},
	}
	var err error
	if e.PollInterval, err = time.ParseDuration(getenv("POLL_INTERVAL", "6h")); err != nil {
		return nil, fmt.Errorf("POLL_INTERVAL: %w", err)
	}
	if e.PollInterval < 5*time.Minute {
		return nil, fmt.Errorf("POLL_INTERVAL must be >= 5m")
	}
	if e.KeepVersions, err = strconv.Atoi(getenv("KEEP_VERSIONS", "3")); err != nil || e.KeepVersions < 1 {
		return nil, fmt.Errorf("KEEP_VERSIONS must be a positive integer")
	}
	// HOST_TOKENS="gitlab.com=glpat-xxx,codeberg.org=yyy"
	for _, kv := range strings.Split(os.Getenv("HOST_TOKENS"), ",") {
		kv = strings.TrimSpace(kv)
		if kv == "" {
			continue
		}
		host, tok, ok := strings.Cut(kv, "=")
		if !ok || host == "" || tok == "" {
			return nil, fmt.Errorf("HOST_TOKENS: bad entry %q", kv)
		}
		e.HostTokens[strings.ToLower(host)] = tok
	}
	if ph := strings.TrimSpace(getenv("PUSH_HOSTS", "ntfy.lan.stavros.fi")); ph != "off" {
		for _, h := range strings.Split(ph, ",") {
			if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
				e.PushHosts = append(e.PushHosts, h)
			}
		}
	}
	if (e.RepoUser == "") != (e.RepoPass == "") {
		return nil, fmt.Errorf("REPO_USER and REPO_PASS must both be set or both empty")
	}
	return e, nil
}

// RepoAddress is the public URL of the F-Droid repo directory.
func (e *Env) RepoAddress() string { return e.PublicURL + "/fdroid/repo" }

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
