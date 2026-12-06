// Package store persists poller state in SQLite (pure Go driver).
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

// Store wraps the SQLite database.
type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS http_cache (
  url TEXT PRIMARY KEY,
  etag TEXT NOT NULL DEFAULT '',
  last_modified TEXT NOT NULL DEFAULT '',
  body BLOB,
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS apps (
  id TEXT PRIMARY KEY,
  signer TEXT NOT NULL DEFAULT '',
  meta TEXT NOT NULL DEFAULT '{}',
  icon TEXT NOT NULL DEFAULT '',
  added INTEGER NOT NULL,
  last_check INTEGER NOT NULL DEFAULT 0,
  last_success INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS versions (
  app_id TEXT NOT NULL,
  version_code INTEGER NOT NULL,
  version_name TEXT NOT NULL,
  apk_name TEXT NOT NULL,
  sha256 TEXT NOT NULL,
  size INTEGER NOT NULL,
  min_sdk INTEGER NOT NULL,
  target_sdk INTEGER NOT NULL,
  max_sdk INTEGER NOT NULL DEFAULT 0,
  permissions TEXT NOT NULL DEFAULT '[]',
  features TEXT NOT NULL DEFAULT '[]',
  nativecode TEXT NOT NULL DEFAULT '[]',
  signer TEXT NOT NULL,
  added INTEGER NOT NULL,
  source_url TEXT NOT NULL DEFAULT '',
  changelog TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (app_id, version_code)
);
CREATE TABLE IF NOT EXISTS seen_assets (
  app_id TEXT NOT NULL,
  key TEXT NOT NULL,
  result TEXT NOT NULL,
  at INTEGER NOT NULL,
  PRIMARY KEY (app_id, key)
);
CREATE TABLE IF NOT EXISTS push_endpoints (
  url TEXT PRIMARY KEY,
  created INTEGER NOT NULL,
  seen INTEGER NOT NULL,
  last_ok INTEGER NOT NULL DEFAULT 0,
  failures INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS repo_pins (
  repo TEXT PRIMARY KEY,
  fingerprint TEXT NOT NULL
);
`

// Open opens (and migrates) the database at path.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// CacheEntry is a conditional-request cache row.
type CacheEntry struct {
	ETag, LastModified string
	Body               []byte
}

// GetCache returns the cached response for url, or nil.
func (s *Store) GetCache(url string) (*CacheEntry, error) {
	var c CacheEntry
	err := s.db.QueryRow(`SELECT etag, last_modified, body FROM http_cache WHERE url=?`, url).
		Scan(&c.ETag, &c.LastModified, &c.Body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &c, err
}

// PutCache stores a response body with its validators.
func (s *Store) PutCache(url string, c CacheEntry) error {
	_, err := s.db.Exec(`INSERT INTO http_cache(url, etag, last_modified, body, updated_at) VALUES(?,?,?,?,?)
		ON CONFLICT(url) DO UPDATE SET etag=excluded.etag, last_modified=excluded.last_modified, body=excluded.body, updated_at=excluded.updated_at`,
		url, c.ETag, c.LastModified, c.Body, time.Now().Unix())
	return err
}

// AppState is the persisted per-app state.
type AppState struct {
	ID          string
	Signer      string
	Meta        Meta
	Icon        string
	Added       int64
	LastCheck   int64
	LastSuccess int64
	LastError   string
}

// Meta is display metadata gathered from sources (overridden by catalog config).
type Meta struct {
	Label        string   `json:"label,omitempty"` // application label from the APK manifest
	Name         string   `json:"name,omitempty"`
	Summary      string   `json:"summary,omitempty"`
	Description  string   `json:"description,omitempty"`
	License      string   `json:"license,omitempty"`
	Author       string   `json:"author,omitempty"`
	WebSite      string   `json:"webSite,omitempty"`
	SourceCode   string   `json:"sourceCode,omitempty"`
	IssueTracker string   `json:"issueTracker,omitempty"`
	Changelog    string   `json:"changelog,omitempty"`
	IconURL      string   `json:"iconUrl,omitempty"`
	Categories   []string `json:"categories,omitempty"`
}

// EnsureApp creates the app row if missing and returns it.
func (s *Store) EnsureApp(id string) (*AppState, error) {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO apps(id, added) VALUES(?, ?)`, id, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	return s.GetApp(id)
}

// GetApp returns app state or nil.
func (s *Store) GetApp(id string) (*AppState, error) {
	var a AppState
	var meta string
	err := s.db.QueryRow(`SELECT id, signer, meta, icon, added, last_check, last_success, last_error FROM apps WHERE id=?`, id).
		Scan(&a.ID, &a.Signer, &meta, &a.Icon, &a.Added, &a.LastCheck, &a.LastSuccess, &a.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(meta), &a.Meta)
	return &a, nil
}

// ListApps returns all app states.
func (s *Store) ListApps() ([]AppState, error) {
	rows, err := s.db.Query(`SELECT id FROM apps ORDER BY id`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := make([]AppState, 0, len(ids))
	for _, id := range ids {
		a, err := s.GetApp(id)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, nil
}

// SetSigner pins the signer for an app.
func (s *Store) SetSigner(id, signer string) error {
	_, err := s.db.Exec(`UPDATE apps SET signer=? WHERE id=?`, signer, id)
	return err
}

// SetMeta replaces the gathered metadata.
func (s *Store) SetMeta(id string, m Meta) error {
	b, _ := json.Marshal(m)
	_, err := s.db.Exec(`UPDATE apps SET meta=? WHERE id=?`, string(b), id)
	return err
}

// SetIcon records the icon file name (relative to repo/icons).
func (s *Store) SetIcon(id, icon string) error {
	_, err := s.db.Exec(`UPDATE apps SET icon=? WHERE id=?`, icon, id)
	return err
}

// RecordCheck records the outcome of a poll for an app.
func (s *Store) RecordCheck(id string, checkErr error) error {
	now := time.Now().Unix()
	if checkErr != nil {
		_, err := s.db.Exec(`UPDATE apps SET last_check=?, last_error=? WHERE id=?`, now, checkErr.Error(), id)
		return err
	}
	_, err := s.db.Exec(`UPDATE apps SET last_check=?, last_success=?, last_error='' WHERE id=?`, now, now, id)
	return err
}

// Version is one published APK.
type Version struct {
	AppID       string
	VersionCode int64
	VersionName string
	APKName     string
	SHA256      string
	Size        int64
	MinSDK      int
	TargetSDK   int
	MaxSDK      int
	Permissions []Permission
	Features    []string
	NativeCode  []string
	Signer      string
	Added       int64
	SourceURL   string
	Changelog   string
}

// Permission is a uses-permission entry.
type Permission struct {
	Name   string `json:"name"`
	MaxSDK int    `json:"maxSdk,omitempty"`
	SDK23  bool   `json:"sdk23,omitempty"`
}

// AddVersion inserts a published version.
func (s *Store) AddVersion(v Version) error {
	perms, _ := json.Marshal(v.Permissions)
	feats, _ := json.Marshal(nonNil(v.Features))
	native, _ := json.Marshal(nonNil(v.NativeCode))
	_, err := s.db.Exec(`INSERT OR REPLACE INTO versions(app_id, version_code, version_name, apk_name, sha256, size,
		min_sdk, target_sdk, max_sdk, permissions, features, nativecode, signer, added, source_url, changelog)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		v.AppID, v.VersionCode, v.VersionName, v.APKName, v.SHA256, v.Size, v.MinSDK, v.TargetSDK, v.MaxSDK,
		string(perms), string(feats), string(native), v.Signer, v.Added, v.SourceURL, v.Changelog)
	return err
}

// DeleteVersion removes a version row.
func (s *Store) DeleteVersion(appID string, code int64) error {
	_, err := s.db.Exec(`DELETE FROM versions WHERE app_id=? AND version_code=?`, appID, code)
	return err
}

// Versions returns versions for an app, newest first.
func (s *Store) Versions(appID string) ([]Version, error) {
	rows, err := s.db.Query(`SELECT app_id, version_code, version_name, apk_name, sha256, size, min_sdk, target_sdk, max_sdk,
		permissions, features, nativecode, signer, added, source_url, changelog FROM versions WHERE app_id=? ORDER BY version_code DESC`, appID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Version
	for rows.Next() {
		var v Version
		var perms, feats, native string
		if err := rows.Scan(&v.AppID, &v.VersionCode, &v.VersionName, &v.APKName, &v.SHA256, &v.Size, &v.MinSDK, &v.TargetSDK,
			&v.MaxSDK, &perms, &feats, &native, &v.Signer, &v.Added, &v.SourceURL, &v.Changelog); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(perms), &v.Permissions)
		_ = json.Unmarshal([]byte(feats), &v.Features)
		_ = json.Unmarshal([]byte(native), &v.NativeCode)
		out = append(out, v)
	}
	return out, rows.Err()
}

// HasSHA reports whether an APK with this hash is already published for the app.
func (s *Store) HasSHA(appID, sha string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM versions WHERE app_id=? AND sha256=?`, appID, sha).Scan(&n)
	return n > 0, err
}

// Seen reports whether an asset key was already processed, and its result.
func (s *Store) Seen(appID, key string) (string, bool, error) {
	var r string
	err := s.db.QueryRow(`SELECT result FROM seen_assets WHERE app_id=? AND key=?`, appID, key).Scan(&r)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return r, err == nil, err
}

// MarkSeen records that an asset key was processed.
func (s *Store) MarkSeen(appID, key, result string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO seen_assets(app_id, key, result, at) VALUES(?,?,?,?)`,
		appID, key, result, time.Now().Unix())
	return err
}

// ForgetSeen clears processed-asset memory for an app (forces re-evaluation).
func (s *Store) ForgetSeen(appID string) error {
	_, err := s.db.Exec(`DELETE FROM seen_assets WHERE app_id=?`, appID)
	return err
}

// RepoPin returns the pinned fingerprint for an upstream F-Droid repo.
func (s *Store) RepoPin(repo string) (string, error) {
	var fp string
	err := s.db.QueryRow(`SELECT fingerprint FROM repo_pins WHERE repo=?`, repo).Scan(&fp)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return fp, err
}

// SetRepoPin pins an upstream F-Droid repo fingerprint.
func (s *Store) SetRepoPin(repo, fp string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO repo_pins(repo, fingerprint) VALUES(?,?)`, repo, fp)
	return err
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
