package main

import (
	"testing"
	"time"
)

func TestTacticsSuiteIsValid(t *testing.T) {
	ts, err := parseEPD(tacticsEPD)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) < 50 {
		t.Fatalf("only %d positions", len(ts))
	}
}

func TestOpeningsAreLegal(t *testing.T) {
	ops := parseOpenings(openingsText)
	if len(ops) < 20 {
		t.Fatalf("only %d openings", len(ops))
	}
	for _, o := range ops {
		if _, err := newGame(o); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGameAdjudication(t *testing.T) {
	for _, c := range []struct {
		moves []string
		want  float64
	}{
		{[]string{"f2f3", "e7e5", "g2g4", "d8h4"}, 0},                                   // fool's mate
		{[]string{"g1f3", "g8f6", "f3g1", "f6g8", "g1f3", "g8f6", "f3g1", "f6g8"}, 0.5}, // threefold
		{[]string{"e2e4"}, -1},                                // still playing
		{[]string{"e2e4", "f7f6", "d2d4", "g7g5", "d1h5"}, 1}, // white mates
	} {
		g, err := newGame(c.moves)
		if err != nil {
			t.Fatal(err)
		}
		if got := g.result(); got != c.want {
			t.Errorf("%v: result %v want %v", c.moves, got, c.want)
		}
	}
}

func TestSolvedMatchesSAN(t *testing.T) {
	ts, err := parseEPD(`r1bqk2r/ppp1nppp/4p3/n5N1/2BPp3/P1P5/2P2PPP/R1BQK2R w KQkq - bm Ba2 Nxf7; id "x";`)
	if err != nil {
		t.Fatal(err)
	}
	if !solved(ts[0], "g5f7") || !solved(ts[0], "c4a2") || solved(ts[0], "g5e4") {
		t.Fatal("solved() disagrees with the bm list")
	}
}

// The current engine must solve more of the tactics suite than the
// milestone-2 engine given the same time per position. At 10 ms the suite
// separates them best (measured 51 vs 44-45 of 59); by 50 ms both near its
// ceiling. One position at a time, so they do not compete for cores.
func TestNewEngineSolvesMoreTactics(t *testing.T) {
	if testing.Short() {
		t.Skip("plays the suite twice")
	}
	ts, _ := parseEPD(tacticsEPD)
	n := solveCount(ts, newEngine, 10*time.Millisecond, 1)
	o := solveCount(ts, oldEngine, 10*time.Millisecond, 1)
	t.Logf("tactics solved: new %d/%d, old %d/%d", n, len(ts), o, len(ts))
	// The race detector slows both engines ~10x, which narrows the gap
	// (measured 29-31 vs 25); there only require no regression.
	if n < o || n == o && !raceEnabled {
		t.Fatalf("new %d, old %d", n, o)
	}
}

// A short match must already show the new engine scoring over 60%. The full
// measurement is `go run ./cmd/selfplay` (60 games at 100 ms: 94-97%).
func TestNewEngineWinsShortMatch(t *testing.T) {
	if testing.Short() {
		t.Skip("plays 10 games")
	}
	w, d, l := match(parseOpenings(openingsText), 10, 20*time.Millisecond, 5)
	if score := (float64(w) + float64(d)/2) / 10; score <= 0.6 {
		t.Fatalf("+%d =%d -%d: %.0f%%", w, d, l, 100*score)
	}
}
