package config

import (
	"strings"
	"testing"
)

func TestParseCatalog(t *testing.T) {
	c, err := ParseCatalog([]byte(`
repo: {name: Mine}
apps:
  - id: app.organicmaps
    source: github
    url: https://github.com/organicmaps/organicmaps
    apkFilter: 'web-release\.apk$'
    signer: "AB:` + strings.Repeat("CD", 31) + `"
`))
	if err != nil {
		t.Fatal(err)
	}
	a := c.Apps[0]
	if c.Repo.Name != "Mine" || a.Filter() == nil || a.Signer != "ab"+strings.Repeat("cd", 31) {
		t.Fatalf("%+v", a)
	}
	bad := []string{
		"apps: [{id: nodots, source: github, url: https://github.com/o/r}]",
		"apps: [{id: a.b, source: play, url: https://x/y}]",
		"apps: [{id: a.b, source: github, url: ftp://x/y}]",
		"apps: [{id: a.b, source: github, url: https://x/y, signer: abc}]",
		"apps: [{id: a.b, source: github, url: https://x/y, apkFilter: '('}]",
		"apps: [{id: a.b, source: github, url: https://x/y}, {id: a.b, source: github, url: https://x/z}]",
		"apps: [{id: a.b, source: github, url: https://x/y, typo: 1}]",
		"apps: [{id: a.b, source: html, url: https://x/y, versionRegex: 'v.*'}]",
	}
	for _, b := range bad {
		if _, err := ParseCatalog([]byte(b)); err == nil {
			t.Errorf("expected error for %s", b)
		}
	}
}
