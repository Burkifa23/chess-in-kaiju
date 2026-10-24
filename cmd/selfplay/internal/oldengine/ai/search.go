// Package ai searches for the best move: iterative deepening, alpha-beta with
// principal variation search, quiescence, and a transposition table.
package ai

import (
	"context"
	"sync"

	engine "chessinkaiju/cmd/selfplay/internal/oldengine"
)

const (
	maxPly   = 64
	maxHist  = 1024
	infinity = 32000
	mate     = 30000
	// ponytail: 2^18 entries (24 B each, ~6 MB) per searcher; grow if deeper searches need it.
	ttSize = 1 << 18
)

const (
	ttExact uint8 = iota + 1
	ttLower
	ttUpper
)

type ttEntry struct {
	key   uint64
	move  engine.Move
	score int32
	depth int8
	flag  uint8
}

// Searcher owns every buffer a search needs, so Search never allocates.
// It is not safe for concurrent use; take one from the pool per search.
type Searcher struct {
	tt      []ttEntry
	moves   [maxPly + 1]engine.MoveList
	scores  [maxPly + 1][256]int32
	killers [maxPly + 1][2]engine.Move
	hist    [maxHist + maxPly]uint64 // game history then search path, for repetitions
	nHist   int
	nodes   uint64
	stop    bool
	ctx     context.Context
}

func NewSearcher() *Searcher { return &Searcher{tt: make([]ttEntry, ttSize)} }

var pool = sync.Pool{New: func() any { return NewSearcher() }}

// Get takes a Searcher from the shared pool; return it with Put.
func Get() *Searcher  { return pool.Get().(*Searcher) }
func Put(s *Searcher) { pool.Put(s) }

// Search returns the best move found before ctx ends or maxDepth is done.
// history holds the hashes of earlier positions in the game (oldest first)
// so the engine can see repetitions. p is restored before returning.
func (s *Searcher) Search(ctx context.Context, p *engine.Position, maxDepth int, history []uint64) engine.Move {
	best, _, _ := s.run(ctx, p, maxDepth, history)
	return best
}

// Result is an analysis of a position, scored for the side to move.
type Result struct {
	Best    engine.Move
	ScoreCP int           // centipawns; meaningless when Mate != 0
	Mate    int           // >0: side to move mates in Mate moves; <0: is mated in -Mate
	Depth   int           // last fully searched depth
	PV      []engine.Move // principal variation, starting with Best
}

// Analyze is Search plus the evaluation and the expected line of play.
func (s *Searcher) Analyze(ctx context.Context, p *engine.Position, maxDepth int, history []uint64) Result {
	best, score, depth := s.run(ctx, p, maxDepth, history)
	r := Result{Best: best, ScoreCP: score, Depth: depth}
	switch {
	case score >= mate-maxPly:
		r.Mate = (mate - score + 1) / 2
	case score <= -mate+maxPly:
		r.Mate = -(mate + score) / 2
	}
	r.PV = s.pv(p, best, depth)
	return r
}

// pv follows transposition-table moves from the root, checking each is legal.
func (s *Searcher) pv(p *engine.Position, best engine.Move, depth int) []engine.Move {
	var line []engine.Move
	var undo []engine.Undo
	for m := best; m != 0 && len(line) < max(depth, 1); {
		var ml engine.MoveList
		p.GenerateLegal(&ml)
		legal := false
		for _, l := range ml.Moves() {
			legal = legal || l == m
		}
		if !legal {
			break
		}
		line = append(line, m)
		undo = append(undo, p.MakeMove(m))
		m = 0
		if e := &s.tt[p.Hash()%ttSize]; e.key == p.Hash() {
			m = e.move
		}
	}
	for i := len(line) - 1; i >= 0; i-- {
		p.UnmakeMove(line[i], undo[i])
	}
	return line
}

func (s *Searcher) run(ctx context.Context, p *engine.Position, maxDepth int, history []uint64) (best engine.Move, score, depth int) {
	s.ctx, s.stop, s.nodes = ctx, false, 0
	if len(history) > maxHist {
		history = history[len(history)-maxHist:]
	}
	s.nHist = copy(s.hist[:], history)
	s.killers = [maxPly + 1][2]engine.Move{}
	if maxDepth > maxPly-1 {
		maxDepth = maxPly - 1
	}

	for d := 1; d <= maxDepth; d++ {
		sc := s.negamax(p, d, 0, -infinity, infinity)
		if s.stop && d > 1 {
			break // incomplete iteration: keep the last finished one
		}
		if e := &s.tt[p.Hash()%ttSize]; e.key == p.Hash() && e.move != 0 {
			best, score, depth = e.move, sc, d
		}
		if s.stop {
			break
		}
	}
	s.ctx = nil
	if best == 0 { // e.g. cancelled before depth 1 stored anything
		p.GenerateLegal(&s.moves[0])
		if s.moves[0].Len() > 0 {
			best = s.moves[0].At(0)
		}
	}
	return best, score, depth
}

func (s *Searcher) checkStop() {
	s.nodes++
	if s.nodes&2047 == 0 && s.ctx.Err() != nil {
		s.stop = true
	}
}

// isRepetition: the current position already occurred since the last
// irreversible move. Treated as a draw inside the search.
func (s *Searcher) isRepetition(p *engine.Position) bool {
	h := p.Hash()
	end := s.nHist - 1 - p.Halfmove()
	if end < 0 {
		end = 0
	}
	for i := s.nHist - 2; i >= end; i -= 2 {
		if s.hist[i] == h {
			return true
		}
	}
	return false
}

func (s *Searcher) negamax(p *engine.Position, depth, ply, alpha, beta int) int {
	s.checkStop()
	if s.stop && ply > 0 {
		return 0
	}
	if ply > 0 && (p.Halfmove() >= 100 || s.isRepetition(p)) {
		return 0
	}
	inCheck := p.InCheck()
	if inCheck {
		depth++ // check extension
	}
	if depth <= 0 || ply >= maxPly-1 {
		return s.quiesce(p, ply, alpha, beta)
	}

	key := p.Hash()
	e := &s.tt[key%ttSize]
	var ttMove engine.Move
	if e.key == key {
		ttMove = e.move
		if ply > 0 && int(e.depth) >= depth {
			sc := int(e.score)
			if e.flag == ttExact || (e.flag == ttLower && sc >= beta) || (e.flag == ttUpper && sc <= alpha) {
				return sc
			}
		}
	}

	ml := &s.moves[ply]
	p.GenerateLegal(ml)
	if ml.Len() == 0 {
		if inCheck {
			return -mate + ply
		}
		return 0
	}
	s.order(ml, ply, ttMove)

	origAlpha := alpha
	bestScore, bestMove := -infinity, engine.Move(0)
	for i := 0; i < ml.Len(); i++ {
		s.pick(ml, ply, i)
		m := ml.At(i)
		u := p.MakeMove(m)
		s.hist[s.nHist] = key
		s.nHist++
		var sc int
		if i == 0 {
			sc = -s.negamax(p, depth-1, ply+1, -beta, -alpha)
		} else { // PVS: prove the move is worse with a null window first
			sc = -s.negamax(p, depth-1, ply+1, -alpha-1, -alpha)
			if sc > alpha && sc < beta {
				sc = -s.negamax(p, depth-1, ply+1, -beta, -alpha)
			}
		}
		s.nHist--
		p.UnmakeMove(m, u)
		if s.stop {
			return 0
		}
		if sc > bestScore {
			bestScore, bestMove = sc, m
		}
		if sc > alpha {
			alpha = sc
		}
		if alpha >= beta {
			if !m.IsCapture() && s.killers[ply][0] != m {
				s.killers[ply][1] = s.killers[ply][0]
				s.killers[ply][0] = m
			}
			break
		}
	}

	flag := ttExact
	if bestScore <= origAlpha {
		flag = ttUpper
	} else if bestScore >= beta {
		flag = ttLower
	}
	*e = ttEntry{key: key, move: bestMove, score: int32(bestScore), depth: int8(depth), flag: flag}
	return bestScore
}

// ponytail: generates all legal moves and skips quiet ones; a captures-only generator is the upgrade.
func (s *Searcher) quiesce(p *engine.Position, ply, alpha, beta int) int {
	s.checkStop()
	if s.stop {
		return 0
	}
	stand := Evaluate(p)
	if stand >= beta {
		return stand
	}
	if stand > alpha {
		alpha = stand
	}
	if ply >= maxPly {
		return stand
	}
	ml := &s.moves[ply]
	p.GenerateLegal(ml)
	s.order(ml, ply, 0)
	for i := 0; i < ml.Len(); i++ {
		s.pick(ml, ply, i)
		m := ml.At(i)
		if !m.IsCapture() && m.Promo() == engine.NoPiece {
			break // ordering puts all captures/promotions first
		}
		u := p.MakeMove(m)
		sc := -s.quiesce(p, ply+1, -beta, -alpha)
		p.UnmakeMove(m, u)
		if s.stop {
			return 0
		}
		if sc >= beta {
			return sc
		}
		if sc > alpha {
			alpha = sc
		}
	}
	return alpha
}

// order scores moves: TT move, then captures by MVV-LVA, promotions, killers, quiet.
func (s *Searcher) order(ml *engine.MoveList, ply int, ttMove engine.Move) {
	sc := &s.scores[ply]
	for i := 0; i < ml.Len(); i++ {
		m := ml.At(i)
		switch {
		case m == ttMove:
			sc[i] = 1 << 20
		case m.IsCapture():
			sc[i] = 1<<16 + int32(pieceValue[m.Captured()]*10-int(m.Moved()))
		case m.Promo() != engine.NoPiece:
			sc[i] = 1<<16 + int32(pieceValue[m.Promo()])
		case m == s.killers[ply][0]:
			sc[i] = 1 << 15
		case m == s.killers[ply][1]:
			sc[i] = 1<<15 - 1
		default:
			sc[i] = 0
		}
	}
}

// pick moves the best remaining move to index i (lazy selection sort).
func (s *Searcher) pick(ml *engine.MoveList, ply, i int) {
	sc := &s.scores[ply]
	best := i
	for j := i + 1; j < ml.Len(); j++ {
		if sc[j] > sc[best] {
			best = j
		}
	}
	ml.Swap(i, best)
	sc[i], sc[best] = sc[best], sc[i]
}
