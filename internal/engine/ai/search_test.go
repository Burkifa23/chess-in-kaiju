package ai

import (
	"context"
	"testing"
	"time"

	"chessinkaiju/internal/engine"
)

func mustFEN(t testing.TB, fen string) *engine.Position {
	t.Helper()
	p, err := engine.ParseFEN(fen)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFindsMateInOne(t *testing.T) {
	p := mustFEN(t, "6k1/5ppp/8/8/8/8/5PPP/3R2K1 w - - 0 1")
	m := NewSearcher().Search(context.Background(), p, 3, nil)
	if m.String() != "d1d8" {
		t.Fatalf("got %s, want d1d8", m)
	}
}

// After the chosen move, every black reply must allow a mate in one.
func TestFindsMateInTwo(t *testing.T) {
	p := mustFEN(t, "7k/8/8/8/8/8/R7/1R4K1 w - - 0 1")
	m := NewSearcher().Search(context.Background(), p, 4, nil)
	p.MakeMove(m)
	var replies engine.MoveList
	p.GenerateLegal(&replies)
	if replies.Len() == 0 {
		t.Fatalf("%s is not a mate in two (stalemate or mate in one)", m)
	}
	for _, r := range replies.Moves() {
		u := p.MakeMove(r)
		if !hasMateInOne(p) {
			t.Fatalf("after %s %s white has no mate", m, r)
		}
		p.UnmakeMove(r, u)
	}
}

func hasMateInOne(p *engine.Position) bool {
	var ml engine.MoveList
	p.GenerateLegal(&ml)
	for _, m := range ml.Moves() {
		u := p.MakeMove(m)
		mate := p.IsCheckmate()
		p.UnmakeMove(m, u)
		if mate {
			return true
		}
	}
	return false
}

func TestTakesHangingQueen(t *testing.T) {
	p := mustFEN(t, "4k3/8/8/3q4/8/8/3R4/4K3 w - - 0 1")
	if m := NewSearcher().Search(context.Background(), p, 4, nil); m.String() != "d2d5" {
		t.Fatalf("got %s, want d2d5", m)
	}
}

func TestSeeksRepetitionWhenLosing(t *testing.T) {
	// Black is a queen down. Kg8 and Kg7 are the only moves; Kg8 repeats a
	// position from the game history, which is a draw and so the best result.
	root := mustFEN(t, "7k/8/8/8/8/8/8/KQ6 b - - 10 30")
	afterKg8 := mustFEN(t, "6k1/8/8/8/8/8/8/KQ6 w - - 11 31")
	hist := []uint64{root.Hash(), afterKg8.Hash(), root.Hash(), afterKg8.Hash()}
	if m := NewSearcher().Search(context.Background(), root, 4, hist); m.String() != "h8g8" {
		t.Fatalf("got %s, want the drawing repetition h8g8", m)
	}
}

func TestSearchStopsOnCancel(t *testing.T) {
	p := mustFEN(t, engine.StartFEN)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	m := NewSearcher().Search(ctx, p, 64, nil)
	if el := time.Since(start); el > 500*time.Millisecond {
		t.Fatalf("search ran %v after deadline", el)
	}
	if _, ok := p.ParseUCI(m.String()); !ok {
		t.Fatalf("returned illegal move %s", m)
	}
	if p.FEN() != engine.StartFEN {
		t.Fatalf("search did not restore position: %s", p.FEN())
	}
}

func TestEvalStartIsBalanced(t *testing.T) {
	if e := Evaluate(mustFEN(t, engine.StartFEN)); e != 0 {
		t.Fatalf("start eval = %d", e)
	}
	// Same position with colours mirrored scores the same for the side to move.
	a := Evaluate(mustFEN(t, "4k3/8/8/8/8/2N5/8/4K3 w - - 0 1"))
	b := Evaluate(mustFEN(t, "4k3/8/2n5/8/8/8/8/4K3 b - - 0 1"))
	if a != b || a <= 0 {
		t.Fatalf("mirror evals %d vs %d", a, b)
	}
}

func TestSearchNoAlloc(t *testing.T) {
	p := mustFEN(t, "r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1")
	s := NewSearcher()
	ctx := context.Background()
	s.Search(ctx, p, 3, nil) // warm
	if n := testing.AllocsPerRun(5, func() { s.Search(ctx, p, 3, nil) }); n != 0 {
		t.Fatalf("Search allocates %v per run", n)
	}
}

func TestPoolReusesSearchers(t *testing.T) {
	s := Get()
	if s == nil {
		t.Fatal("nil searcher")
	}
	Put(s)
}

func BenchmarkSearchDepth5(b *testing.B) {
	p := mustFEN(b, "r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1")
	s := NewSearcher()
	b.ReportAllocs()
	for b.Loop() {
		s.Search(context.Background(), p, 5, nil)
	}
}
