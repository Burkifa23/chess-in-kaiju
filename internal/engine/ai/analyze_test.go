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
