package ai

import (
	"context"
	"math/rand/v2"
	"time"

	"chessinkaiju/internal/engine"
)

// Level is how strongly the engine plays.
type Level struct {
	Depth  int           // search depth cap
	Think  time.Duration // time per move
	Noise  int           // up to this many centipawns of random error on each root move
	Random float64       // chance of playing any legal move at all (a beginner's blunder)
}

// ponytail: hand-set, not rated; calibrate against human results once games are logged.
var levels = [...]Level{
	{Depth: 1, Think: 200 * time.Millisecond, Noise: 150, Random: 0.25},
	{Depth: 2, Think: 300 * time.Millisecond, Noise: 80, Random: 0.08},
	{Depth: 4, Think: 500 * time.Millisecond, Noise: 30},
	{Depth: 8, Think: time.Second},
	{Depth: maxPly - 1, Think: 2 * time.Second},
}

// LevelOf returns difficulty n, 1 (beginner) to 5 (full strength), clamped.
func LevelOf(n int) Level { return levels[min(max(n, 1), len(levels))-1] }

// SearchLevel plays a move at the given level: a book move when there is
// one, otherwise a search limited by the level and weakened by its noise.
func (s *Searcher) SearchLevel(ctx context.Context, p *engine.Position, lv Level, history []uint64) engine.Move {
	if m, ok := BookMove(p); ok {
		return m
	}
	ctx, cancel := context.WithTimeout(ctx, lv.Think)
	defer cancel()
	var ml engine.MoveList
	p.GenerateLegal(&ml)
	if ml.Len() == 0 {
		return 0
	}
	if rand.Float64() < lv.Random {
		return ml.At(rand.IntN(ml.Len()))
	}
	if lv.Noise == 0 {
		return s.Search(ctx, p, lv.Depth, history)
	}
	// Score every root move exactly, then blur the scores before choosing.
	s.begin(ctx, history)
	defer func() { s.ctx = nil }()
	key := p.Hash()
	best, bestScore := ml.At(0), -2*infinity
	for _, m := range ml.Moves() {
		u := p.MakeMove(m)
		s.hist[s.nHist] = key
		s.nHist++
		sc := -s.negamax(p, lv.Depth-1, 1, -infinity, infinity, true)
		s.nHist--
		p.UnmakeMove(m, u)
		if s.stop {
			break
		}
		if sc += rand.IntN(2*lv.Noise+1) - lv.Noise; sc > bestScore {
			best, bestScore = m, sc
		}
	}
	return best
}
