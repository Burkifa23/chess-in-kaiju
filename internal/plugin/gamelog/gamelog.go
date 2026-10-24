// Package gamelog is an observe-only plugin: it writes a PGN file for every
// finished game. Enable with -plugins=gamelog:<directory>.
package gamelog

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"chessinkaiju/internal/match"
	"chessinkaiju/internal/pgn"
	"chessinkaiju/internal/plugin"
)

func init() {
	plugin.Register("gamelog", func(dir string) (match.Observer, error) {
		if dir == "" {
			return nil, errors.New("needs a directory: gamelog:<dir>")
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		return logger{dir: dir}, nil
	})
}

type logger struct {
	match.NopObserver
	dir string
}

// Ended writes <dir>/<game id>.pgn. Each game writes its own file, so
// concurrent rooms never share state.
func (l logger) Ended(g match.GameView) {
	text, err := pgn.Render(g, time.Now())
	if err != nil {
		slog.Error("gamelog: bad game record", "id", g.ID, "err", err)
		return
	}
	name := filepath.Join(l.dir, filepath.Base(g.ID)+".pgn")
	if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
		slog.Error("gamelog: write failed", "file", name, "err", err)
	}
}
