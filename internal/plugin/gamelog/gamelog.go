// Package gamelog is an observe-only plugin: it writes a PGN file for every
// finished game. Enable with -plugins=gamelog:<directory>.
package gamelog

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"chessinkaiju/internal/engine"
	"chessinkaiju/internal/match"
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
	pgn, err := PGN(g, time.Now())
	if err != nil {
		slog.Error("gamelog: bad game record", "id", g.ID, "err", err)
		return
	}
	name := filepath.Join(l.dir, filepath.Base(g.ID)+".pgn")
	if err := os.WriteFile(name, []byte(pgn), 0o644); err != nil {
		slog.Error("gamelog: write failed", "file", name, "err", err)
	}
}

// PGN renders a finished game in PGN export format.
func PGN(g match.GameView, date time.Time) (string, error) {
	fen := g.Config.FEN
	if fen == "" {
		fen = engine.StartFEN
	}
	pos, err := engine.ParseFEN(fen)
	if err != nil {
		return "", err
	}
	player := func(ai bool) string {
		if ai {
			return "AI"
		}
		return "Player"
	}
	result := g.State.Result
	if result == "" {
		result = "*"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "[Event \"Chess in Kaiju\"]\n[Site \"kaiju-server\"]\n[Date \"%s\"]\n[Round \"-\"]\n", date.Format("2006.01.02"))
	fmt.Fprintf(&sb, "[White \"%s\"]\n[Black \"%s\"]\n[Result \"%s\"]\n", player(g.Config.AI[0]), player(g.Config.AI[1]), result)
	if fen != engine.StartFEN {
		fmt.Fprintf(&sb, "[SetUp \"1\"]\n[FEN \"%s\"]\n", fen)
	}
	if t := termination[g.State.Status]; t != "" {
		fmt.Fprintf(&sb, "[Termination \"%s\"]\n", t)
	}
	sb.WriteByte('\n')

	// Move numbers follow the start position: "1... Rxd1+" if black moves first.
	num, _ := fullmove(fen)
	for i, uci := range g.Moves {
		m, ok := pos.ParseUCI(uci)
		if !ok {
			return "", fmt.Errorf("illegal move %s at ply %d", uci, i+1)
		}
		switch {
		case pos.Side() == engine.White:
			fmt.Fprintf(&sb, "%d. ", num)
		case i == 0:
			fmt.Fprintf(&sb, "%d... ", num)
		}
		sb.WriteString(pos.SAN(m))
		sb.WriteByte(' ')
		if pos.Side() == engine.Black {
			num++
		}
		pos.MakeMove(m)
	}
	sb.WriteString(result)
	sb.WriteByte('\n')
	return sb.String(), nil
}

// termination maps room statuses to PGN's standard Termination values.
var termination = map[string]string{
	"checkmate": "normal", "stalemate": "normal", "threefold": "normal", "fifty": "normal",
	"insufficient": "normal", "resign": "normal", "agreed": "normal",
	"timeout": "time forfeit", "aborted": "abandoned",
}

func fullmove(fen string) (int, error) {
	f := strings.Fields(fen)
	var n int
	_, err := fmt.Sscan(f[len(f)-1], &n)
	return n, err
}
