package source

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"stavstore/server/internal/config"
)

// Local publishes APKs dropped into a directory (used for StavStore's own builds).
// Files are considered when their name starts with the app id, or matches apkFilter.
type Local struct{ Dir string }

// Latest implements Source.
func (l *Local) Latest(_ context.Context, app *config.App) (*Release, error) {
	entries, err := os.ReadDir(l.Dir)
	if os.IsNotExist(err) {
		return nil, ErrNoRelease
	}
	if err != nil {
		return nil, err
	}
	type f struct {
		a     Asset
		mtime int64
	}
	var fs []f
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".apk") {
			continue
		}
		if flt := app.Filter(); flt != nil {
			if !flt.MatchString(e.Name()) {
				continue
			}
		} else if !strings.HasPrefix(e.Name(), app.ID) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		p := filepath.Join(l.Dir, e.Name())
		fs = append(fs, f{Asset{Name: e.Name(), URL: "file://" + p, Size: info.Size(),
			Key: fmt.Sprintf("local:%s|%d|%d", e.Name(), info.Size(), info.ModTime().UnixNano())}, info.ModTime().UnixNano()})
	}
	if len(fs) == 0 {
		return nil, ErrNoRelease
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].mtime > fs[j].mtime })
	return &Release{Assets: []Asset{fs[0].a}}, nil
}
