package ai

import (
	"context"
	"testing"
	"time"

	"chessinkaiju/internal/engine"
)

func TestLevelsGetStronger(t *testing.T) {
	if LevelOf(0) != LevelOf(1) || LevelOf(99) != LevelOf(5) {
		t.Fatal("levels outside 1-5 are not clamped")
	}
	for n := 2; n <= 5; n++ {
		a, b := LevelOf(n-1), LevelOf(n)
		if b.Depth <= a.Depth || b.Think < a.Think || b.Noise > a.Noise || b.Random > a.Random || a == b {
			t.Errorf("level %d %+v is not stronger than %d %+v", n, b, n-1, a)
		}
	}
	if top := LevelOf(5); top.Noise != 0 || top.Random != 0 {
		t.Errorf("top level plays weakened: %+v", top)
	}
}

const hangingQueen = "4k3/8/8/3q4/8/8/3R4/4K3 w - - 0 1"

func TestTopLevelTakesHangingQueen(t *testing.T) {
	if m := NewSearcher().SearchLevel(context.Background(), mustFEN(t, hangingQueen), LevelOf(5), nil); m.String() != "d2d5" {
		t.Fatalf("got %s", m)
	}
}

// A beginner must be able to win: level 1 sometimes misses even a free queen,
// but it is not random either.
func TestLevelOneIsFallible(t *testing.T) {
	s := NewSearcher()
	hits := 0
	for range 60 {
		if s.SearchLevel(context.Background(), mustFEN(t, hangingQueen), LevelOf(1), nil).String() == "d2d5" {
			hits++
		}
	}
	if hits < 30 || hits > 57 {
		t.Fatalf("level 1 took the queen %d/60 times", hits)
	}
}

func TestLevelNoiseVariesPlay(t *testing.T) {
	s := NewSearcher()
	distinct := func(lv Level) int {
		seen := map[engine.Move]bool{}
		for range 30 {
			seen[s.SearchLevel(context.Background(), mustFEN(t, "r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1"), lv, nil)] = true // out of book
		}
		return len(seen)
	}
	if n := distinct(Level{Depth: 1, Think: time.Second}); n != 1 {
		t.Errorf("no noise: %d distinct moves", n)
	}
	if n := distinct(Level{Depth: 1, Think: time.Second, Noise: 300}); n < 2 {
		t.Errorf("noise 300: %d distinct moves", n)
	}
}

func TestLevelUsesBook(t *testing.T) {
	b, _ := parseBook(bookText)
	p := mustFEN(t, engine.StartFEN)
	m := NewSearcher().SearchLevel(context.Background(), p, LevelOf(3), nil)
	for _, e := range b[p.Hash()] {
		if e.move == m {
			return
		}
	}
	t.Fatalf("%s is not a book move", m)
}

func TestSearchLevelRespectsThinkTime(t *testing.T) {
	start := time.Now()
	m := NewSearcher().SearchLevel(context.Background(), mustFEN(t, "r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1"),
		Level{Depth: 64, Think: 100 * time.Millisecond}, nil)
	if el := time.Since(start); el > 600*time.Millisecond || m == 0 {
		t.Fatalf("took %v, move %s", el, m)
	}
}
