package gamelog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"chessinkaiju/internal/match"
	"chessinkaiju/internal/plugin"
)

func TestWritesPGNOfFinishedGame(t *testing.T) {
	dir := t.TempDir()
	obs, err := plugin.Build("gamelog:" + dir)
	if err != nil {
		t.Fatal(err)
	}
	g := match.GameView{
		ID:     "abc123",
		Config: match.Config{AI: [2]bool{false, true}},
		Moves:  []string{"e2e4", "e7e5", "f1c4", "b8c6", "d1h5", "g8f6", "h5f7"},
		State:  match.State{Status: "checkmate", Result: "1-0"},
	}
	obs.Ended(g)
	b, err := os.ReadFile(filepath.Join(dir, "abc123.pgn"))
	if err != nil {
		t.Fatal(err)
	}
	pgn := string(b)
	for _, want := range []string{`[White "Player"]`, `[Black "AI"]`, `[Result "1-0"]`, `[Termination "normal"]`,
		"1. e4 e5 2. Bc4 Nc6 3. Qh5 Nf6 4. Qxf7# 1-0"} {
		if !strings.Contains(pgn, want) {
			t.Errorf("missing %q in:\n%s", want, pgn)
		}
	}
}

func TestCustomStartGetsFENHeader(t *testing.T) {
	dir := t.TempDir()
	obs, _ := plugin.Build("gamelog:" + dir)
	obs.Ended(match.GameView{ID: "x", Config: match.Config{FEN: "4k3/8/8/8/8/8/3r4/3NK3 b - - 0 1"}, Moves: []string{"d2d1"}, State: match.State{Result: "0-1"}})
	b, _ := os.ReadFile(filepath.Join(dir, "x.pgn"))
	if !strings.Contains(string(b), `[SetUp "1"]`) || !strings.Contains(string(b), "1... Rxd1+") {
		t.Fatalf("got:\n%s", b)
	}
}

func TestNeedsDirectory(t *testing.T) {
	if _, err := plugin.Build("gamelog"); err == nil {
		t.Fatal("gamelog without a directory accepted")
	}
}

func TestTerminationTags(t *testing.T) {
	for status, want := range map[string]string{"checkmate": "normal", "resign": "normal", "stalemate": "normal", "timeout": "time forfeit", "aborted": "abandoned"} {
		pgn, err := PGN(match.GameView{State: match.State{Status: status, Result: "*"}}, time.Now())
		if err != nil || !strings.Contains(pgn, `[Termination "`+want+`"]`) {
			t.Errorf("%s: %v %s", status, err, pgn)
		}
	}
}
