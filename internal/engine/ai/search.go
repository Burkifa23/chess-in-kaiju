// Package ai searches for the best move: iterative deepening with aspiration
// windows, alpha-beta with principal variation search, null-move pruning,
// late-move reductions, quiescence, and a transposition table.
package ai

import (
	"context"
	"math"
	"sync"

	"chessinkaiju/internal/engine"
)

const (
	maxPly   = 64
	maxHist  = 1024
	maxMulti = 8 // most lines AnalyzeMulti reports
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
	tt       []ttEntry
	moves    [maxPly + 1]engine.MoveList
	scores   [maxPly + 1][256]int32
	killers  [maxPly + 1][2]engine.Move
	history  [2][64][64]int32         // quiet moves that caused cutoffs, by side, from, to
	hist     [maxHist + maxPly]uint64 // game history then search path, for repetitions
	nHist    int
	excluded [maxMulti]engine.Move // root moves to skip (multi-PV)
	nExcl    int
	rootBest engine.Move
	nodes    uint64
	stop     bool
	ctx      context.Context
}

func NewSearcher() *Searcher { return &Searcher{tt: make([]ttEntry, ttSize)} }

var pool = sync.Pool{New: func() any { return NewSearcher() }}

// Get takes a Searcher from the shared pool; return it with Put.
func Get() *Searcher  { return pool.Get().(*Searcher) }
func Put(s *Searcher) { pool.Put(s) }

// lmr[depth][moveIndex] is how many plies a late quiet move is reduced by.
var lmr [64][64]int8

func init() {
	for d := 1; d < 64; d++ {
		for i := 1; i < 64; i++ {
			lmr[d][i] = int8(0.5 + math.Log(float64(d))*math.Log(float64(i))/2.5)
		}
	}
}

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
	Nodes   uint64        // positions visited by the whole search
}

// Analyze is Search plus the evaluation and the expected line of play.
func (s *Searcher) Analyze(ctx context.Context, p *engine.Position, maxDepth int, history []uint64) Result {
	best, score, depth := s.run(ctx, p, maxDepth, history)
	return s.result(p, best, score, depth)
}

func (s *Searcher) result(p *engine.Position, best engine.Move, score, depth int) Result {
	r := Result{Best: best, ScoreCP: score, Depth: depth, Nodes: s.nodes}
	switch {
	case score >= mate-maxPly:
		r.Mate = (mate - score + 1) / 2
	case score <= -mate+maxPly:
		r.Mate = -(mate + score) / 2
	}
	r.PV = s.pv(p, best, depth)
	return r
}

// AnalyzeMulti reports the n best moves (at most maxMulti), best first, each
// with its own score and line: the search is repeated at every depth with
// the moves already found excluded at the root.
func (s *Searcher) AnalyzeMulti(ctx context.Context, p *engine.Position, maxDepth, n int, history []uint64) []Result {
	s.begin(ctx, history)
	defer func() { s.ctx, s.nExcl = nil, 0 }()
	var legal engine.MoveList
	p.GenerateLegal(&legal)
	n = min(n, legal.Len(), maxMulti)
	maxDepth = min(maxDepth, maxPly-1)
	var lines []Result
	for d := 1; d <= maxDepth && n > 0; d++ {
		cur := make([]Result, 0, n)
		s.nExcl = 0
		for len(cur) < n {
			sc := s.negamax(p, d, 0, -infinity, infinity, true)
			if s.stop {
				break
			}
			cur = append(cur, s.result(p, s.rootBest, sc, d))
			s.excluded[s.nExcl] = s.rootBest
			s.nExcl++
		}
		if len(cur) < n { // stopped mid-depth: keep the last complete set
			if lines == nil {
				lines = cur
			}
			break
		}
		lines = cur
	}
	if len(lines) == 0 && legal.Len() > 0 {
		lines = []Result{{Best: legal.At(0), PV: []engine.Move{legal.At(0)}}}
	}
	for i := range lines {
		lines[i].Nodes = s.nodes
	}
	return lines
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

func (s *Searcher) begin(ctx context.Context, history []uint64) {
	s.ctx, s.stop, s.nodes, s.nExcl, s.rootBest = ctx, false, 0, 0, 0
	if len(history) > maxHist {
		history = history[len(history)-maxHist:]
	}
	s.nHist = copy(s.hist[:], history)
	s.killers = [maxPly + 1][2]engine.Move{}
	s.history = [2][64][64]int32{}
}

func (s *Searcher) run(ctx context.Context, p *engine.Position, maxDepth int, history []uint64) (best engine.Move, score, depth int) {
	s.begin(ctx, history)
	maxDepth = min(maxDepth, maxPly-1)
	for d := 1; d <= maxDepth; d++ {
		// Aspiration window: expect a score near the last one, widen on a miss.
		alpha, beta, delta := -infinity, infinity, 40
		if d >= 4 {
			alpha, beta = max(score-delta, -infinity), min(score+delta, infinity)
		}
		var sc int
		for {
			sc = s.negamax(p, d, 0, alpha, beta, true)
			if s.stop {
				break
			}
			delta *= 2
			if sc <= alpha {
				alpha = max(sc-delta, -infinity)
			} else if sc >= beta {
				beta = min(sc+delta, infinity)
			} else {
				break
			}
		}
		if s.stop && d > 1 {
			break // incomplete iteration: keep the last finished one
		}
		if s.rootBest != 0 {
			best, score, depth = s.rootBest, sc, d
		}
		if s.stop {
			break
		}
	}
	s.ctx = nil
	if best == 0 { // e.g. cancelled before depth 1 finished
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

// Mate scores count plies from the root; the TT stores them counted from
// the node instead, so a hit at another ply still gives the right distance.
func toTT(sc, ply int) int {
	switch {
	case sc >= mate-maxPly:
		return sc + ply
	case sc <= -mate+maxPly:
		return sc - ply
	}
	return sc
}

func fromTT(sc, ply int) int {
	switch {
	case sc >= mate-maxPly:
		return sc - ply
	case sc <= -mate+maxPly:
		return sc + ply
	}
	return sc
}

// canNull: passing is only safe to assume worse than moving when the side to
// move has a piece; king and pawn endings are full of zugzwang.
func canNull(p *engine.Position) bool {
	c := p.Side()
	return p.Pieces(c)&^(p.Bitboard(c, engine.Pawn)|p.Bitboard(c, engine.King)) != 0
}

func (s *Searcher) isExcluded(m engine.Move) bool {
	for _, x := range s.excluded[:s.nExcl] {
		if x == m {
			return true
		}
	}
	return false
}

func (s *Searcher) negamax(p *engine.Position, depth, ply, alpha, beta int, nullOK bool) int {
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
	pvNode := beta-alpha > 1

	key := p.Hash()
	e := &s.tt[key%ttSize]
	var ttMove engine.Move
	if e.key == key {
		ttMove = e.move
		if ply > 0 && int(e.depth) >= depth {
			sc := fromTT(int(e.score), ply)
			if e.flag == ttExact || (e.flag == ttLower && sc >= beta) || (e.flag == ttUpper && sc <= alpha) {
				return sc
			}
		}
	}

	// Null move: if passing still fails high, a real move surely would.
	if nullOK && !pvNode && !inCheck && depth >= 3 && canNull(p) && Evaluate(p) >= beta {
		r := 3 + depth/6
		u := p.MakeNullMove()
		s.hist[s.nHist] = key
		s.nHist++
		sc := -s.negamax(p, depth-1-r, ply+1, -beta, -beta+1, false)
		s.nHist--
		p.UnmakeNullMove(u)
		if s.stop {
			return 0
		}
		if sc >= beta {
			return min(sc, mate-maxPly-1) // never trust an unproven mate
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
	s.order(p, ml, ply, ttMove)

	origAlpha := alpha
	bestScore, bestMove := -infinity, engine.Move(0)
	searched := 0
	for i := 0; i < ml.Len(); i++ {
		s.pick(ml, ply, i)
		m := ml.At(i)
		if ply == 0 && s.isExcluded(m) {
			continue
		}
		quiet := !m.IsCapture() && m.Promo() == engine.NoPiece
		u := p.MakeMove(m)
		s.hist[s.nHist] = key
		s.nHist++
		var sc int
		if searched == 0 {
			sc = -s.negamax(p, depth-1, ply+1, -beta, -alpha, true)
		} else {
			// Late-move reduction: quiet moves ordered late rarely matter,
			// so search them shallower and re-search only if they surprise.
			// Never at the root, where quiet sacrifices (WAC's Qg6, Qh6) hide.
			r := 0
			if ply > 0 && depth >= 3 && searched >= 3 && quiet && !inCheck && !p.InCheck() &&
				m != s.killers[ply][0] && m != s.killers[ply][1] {
				r = int(lmr[min(depth, 63)][min(searched, 63)])
				if pvNode {
					r--
				}
				r = max(0, min(r, depth-2))
			}
			sc = -s.negamax(p, depth-1-r, ply+1, -alpha-1, -alpha, true)
			if sc > alpha && r > 0 {
				sc = -s.negamax(p, depth-1, ply+1, -alpha-1, -alpha, true)
			}
			if sc > alpha && sc < beta { // PVS: the null window failed high
				sc = -s.negamax(p, depth-1, ply+1, -beta, -alpha, true)
			}
		}
		searched++
		s.nHist--
		p.UnmakeMove(m, u)
		if s.stop {
			return 0
		}
		if sc > bestScore {
			bestScore, bestMove = sc, m
			if ply == 0 {
				s.rootBest = m
			}
		}
		if sc > alpha {
			alpha = sc
		}
		if alpha >= beta {
			if quiet {
				if s.killers[ply][0] != m {
					s.killers[ply][1] = s.killers[ply][0]
					s.killers[ply][0] = m
				}
				h := &s.history[p.Side()][m.From()][m.To()]
				*h = min(*h+int32(depth*depth), 1<<14)
			}
			break
		}
	}

	if ply == 0 && s.nExcl > 0 {
		return bestScore // a verdict on only some root moves is not the root's
	}
	flag := ttExact
	if bestScore <= origAlpha {
		flag = ttUpper
	} else if bestScore >= beta {
		flag = ttLower
	}
	*e = ttEntry{key: key, move: bestMove, score: int32(toTT(bestScore, ply)), depth: int8(depth), flag: flag}
	return bestScore
}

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
	p.GenerateCaptures(ml)
	s.order(p, ml, ply, 0)
	for i := 0; i < ml.Len(); i++ {
		s.pick(ml, ply, i)
		m := ml.At(i)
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

// order scores moves: TT move, then captures by MVV-LVA, promotions,
// killers, then quiet moves by history.
func (s *Searcher) order(p *engine.Position, ml *engine.MoveList, ply int, ttMove engine.Move) {
	sc := &s.scores[ply]
	side := p.Side()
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
			sc[i] = s.history[side][m.From()][m.To()]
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
