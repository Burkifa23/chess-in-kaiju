package ai

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestAnalyzeMateInOne(t *testing.T) {
	p := mustFEN(t, "6k1/5ppp/8/8/8/8/5PPP/3R2K1 w - - 0 1")
	r := NewSearcher().Analyze(context.Background(), p, 4, nil)
	if r.Best.String() != "d1d8" || r.Mate != 1 || len(r.PV) == 0 || r.PV[0] != r.Best || r.Depth < 1 {
		t.Fatalf("%+v", r)
	}
}

func TestAnalyzeScoreIsFromSideToMove(t *testing.T) {
	up := NewSearcher().Analyze(context.Background(), mustFEN(t, "4k3/8/8/8/8/8/8/3QK3 w - - 0 1"), 3, nil)
	down := NewSearcher().Analyze(context.Background(), mustFEN(t, "4k3/8/8/8/8/8/8/3QK3 b - - 0 1"), 3, nil)
	if up.ScoreCP < 500 || down.ScoreCP > -500 || up.Mate != 0 {
		t.Fatalf("white to move %+v, black to move %+v", up, down)
	}
}

func TestAnalyzeBeingMatedIsNegative(t *testing.T) {
	// Black to move, mated next move whatever it does.
	r := NewSearcher().Analyze(context.Background(), mustFEN(t, "k7/8/1K6/8/8/8/8/7R b - - 0 1"), 4, nil) // only Kb8, then Rh8#
	if r.Mate != -1 {
		t.Fatalf("%+v", r)
	}
}

func TestWithSlotBoundsConcurrency(t *testing.T) {
	var wg sync.WaitGroup
	for range 4 * SlotCap() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			WithSlot(context.Background(), func(*Searcher) { time.Sleep(20 * time.Millisecond) })
		}()
	}
	wg.Wait()
	if p := PeakSlots(); p == 0 || p > SlotCap() {
		t.Fatalf("peak %d, cap %d", p, SlotCap())
	}
}

func TestWithSlotGivesUpOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	held := make(chan struct{})
	release := make(chan struct{})
	for range SlotCap() { // fill every slot
		go WithSlot(context.Background(), func(*Searcher) { held <- struct{}{}; <-release })
		<-held
	}
	defer close(release)
	if WithSlot(ctx, func(*Searcher) { t.Fatal("ran without a slot") }) {
		t.Fatal("reported running")
	}
}

func TestAnalyzeMultiLines(t *testing.T) {
	p := mustFEN(t, "r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1")
	lines := NewSearcher().AnalyzeMulti(context.Background(), p, 4, 3, nil)
	if len(lines) != 3 {
		t.Fatalf("%d lines", len(lines))
	}
	seen := map[string]bool{}
	for i, l := range lines {
		if seen[l.Best.String()] || len(l.PV) == 0 || l.PV[0] != l.Best || l.Depth != 4 {
			t.Fatalf("line %d: %+v", i, l)
		}
		seen[l.Best.String()] = true
		if i > 0 && l.ScoreCP > lines[i-1].ScoreCP {
			t.Fatalf("line %d scores %d above line %d's %d", i, l.ScoreCP, i-1, lines[i-1].ScoreCP)
		}
	}
	if p.FEN() != "r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1" {
		t.Fatal("position not restored")
	}
}

func TestAnalyzeMultiMateFirst(t *testing.T) {
	lines := NewSearcher().AnalyzeMulti(context.Background(), mustFEN(t, "6k1/5ppp/8/8/8/8/5PPP/3R2K1 w - - 0 1"), 4, 2, nil)
	if len(lines) != 2 || lines[0].Best.String() != "d1d8" || lines[0].Mate != 1 || lines[1].Mate == 1 {
		t.Fatalf("%+v", lines)
	}
}

func TestAnalyzeMultiCapsAtLegalMoves(t *testing.T) {
	// Only Kb8 is legal.
	if lines := NewSearcher().AnalyzeMulti(context.Background(), mustFEN(t, "k7/8/1K6/8/8/8/8/7R b - - 0 1"), 3, 5, nil); len(lines) != 1 {
		t.Fatalf("%d lines for a position with 1 legal move", len(lines))
	}
}

// Searches with root moves excluded must not leave their partial verdict in
// the TT as the root's entry.
func TestAnalyzeMultiKeepsRootEntryHonest(t *testing.T) {
	s := NewSearcher()
	p := mustFEN(t, "6k1/5ppp/8/8/8/8/5PPP/3R2K1 w - - 0 1")
	lines := s.AnalyzeMulti(context.Background(), p, 4, 3, nil)
	if e := s.tt[p.Hash()%ttSize]; e.key == p.Hash() && e.move != lines[0].Best {
		t.Fatalf("root TT move %s, best line %s", e.move, lines[0].Best)
	}
}
