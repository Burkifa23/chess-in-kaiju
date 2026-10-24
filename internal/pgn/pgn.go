// Package pgn renders finished games in PGN export format.
package pgn

import (
	"fmt"
	"strings"
	"time"

	"chessinkaiju/internal/engine"
	"chessinkaiju/internal/match"
)

// Render returns a finished game in PGN export format, naming the players
// "Player" and "AI".
func Render(g match.GameView, date time.Time) (string, error) {
	return RenderNamed(g, date, "", "")
}

// RenderNamed is Render with the players' names ("" = Player or AI).
func RenderNamed(g match.GameView, date time.Time, white, black string) (string, error) {
	fen := g.Config.FEN
	if fen == "" {
		fen = engine.StartFEN
	}
	pos, err := engine.ParseFEN(fen)
	if err != nil {
		return "", err
	}
	player := func(c int) string {
		switch {
		case c == 0 && white != "":
			return white
		case c == 1 && black != "":
			return black
		case g.Config.AI[c]:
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
	fmt.Fprintf(&sb, "[White \"%s\"]\n[Black \"%s\"]\n[Result \"%s\"]\n", player(0), player(1), result)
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

// Termination is the PGN Termination tag value for a room status ("" if none).
func Termination(status string) string { return termination[status] }

func fullmove(fen string) (int, error) {
	f := strings.Fields(fen)
	var n int
	_, err := fmt.Sscan(f[len(f)-1], &n)
	return n, err
}
