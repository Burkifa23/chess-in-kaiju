package pgn

import (
	"strings"
	"testing"
	"time"

	"chessinkaiju/internal/match"
)

func TestTerminationTags(t *testing.T) {
	for status, want := range map[string]string{"checkmate": "normal", "resign": "normal", "stalemate": "normal", "timeout": "time forfeit", "aborted": "abandoned"} {
		pgn, err := Render(match.GameView{State: match.State{Status: status, Result: "*"}}, time.Now())
		if err != nil || !strings.Contains(pgn, `[Termination "`+want+`"]`) {
			t.Errorf("%s: %v %s", status, err, pgn)
		}
	}
}
