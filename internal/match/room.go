// Package match runs one game: turn order, clocks, draw rules, and an
// optional AI seat. Each Room owns its state inside a single goroutine;
// players talk to it only through Do, so no locks are needed.
package match

import (
	"context"
	"errors"
	"slices"
	"time"

	"chessinkaiju/internal/engine"
	"chessinkaiju/internal/engine/ai"
)

// TimeControl: Base per player, Fischer increment Inc added after each move,
// and US delay Delay: the first Delay of every turn is free.
type TimeControl struct {
	Base, Inc, Delay time.Duration
}

type Config struct {
	ID       string // for observers; the room itself does not use it
	FEN      string // empty = standard start
	TC       TimeControl
	AI       [2]bool   // which seats the engine plays
	AIDepth  int       // 0 = default; used when AILevel is 0
	AILevel  int       // 1 (beginner) to 5 (full strength), ai.LevelOf; 0 = plain search to AIDepth
	Seats    [2]string // opaque per-seat ids (session tokens), carried for observers
	Accounts [2]int64  // player account ids (0 = guest or AI), carried for observers
	Rated    bool      // the result changes ratings; carried for observers
	Observer Observer  // nil = none

	// Restoring a game after a restart: Moves are replayed from FEN,
	// Remaining (if non-zero) replaces Base, and Restored suppresses Started.
	Moves     []string
	Remaining [2]time.Duration
	Restored  bool
}

type ActionKind int

const (
	MoveAction ActionKind = iota
	Resign
	OfferDraw
	AcceptDraw
	Join    // attach Out to Seat; the seat immediately gets the current state
	Leave   // detach Out from the seat if still attached; the clock keeps running
	Watch   // add Out as a spectator; it immediately gets the current state (Seat is ignored)
	Unwatch // remove spectator Out
)

type Action struct {
	Kind ActionKind
	Seat engine.Color
	UCI  string
	Out  chan<- State
}

// State is a full snapshot, sent after every change. It is also the wire
// format, so a client that missed messages only needs the latest one.
type State struct {
	FEN       string       `json:"fen"`
	Turn      engine.Color `json:"turn"` // 0 white, 1 black
	WhiteMs   int64        `json:"white_ms"`
	BlackMs   int64        `json:"black_ms"`
	At        int64        `json:"at"` // unix ms when the clocks were read
	DelayMs   int64        `json:"delay_ms,omitempty"`
	Legal     []string     `json:"legal"`
	Last      string       `json:"last,omitempty"`
	Status    string       `json:"status"` // playing, checkmate, stalemate, threefold, fifty, insufficient, timeout, resign, agreed, aborted
	Result    string       `json:"result,omitempty"`
	DrawOffer string       `json:"draw_offer,omitempty"` // "white" or "black"
	Err       string       `json:"err,omitempty"`        // only on the state sent back to a rejected action
}

const defaultAIDepth = 6

type Room struct {
	cfg     Config
	actions chan Action
	done    chan struct{}

	pos       *engine.Position
	hashes    []uint64 // every position so far, current last
	moves     []string // UCI history, for observers
	out       [2]chan<- State
	watchers  []chan<- State // spectators: every broadcast, never a rejected move
	remaining [2]time.Duration
	turnStart time.Time
	last      string
	drawOffer int // 0 none, 1 white offered, 2 black offered
	status    string
	result    string

	aiMoves  chan engine.Move
	aiCancel context.CancelFunc
}

func New(cfg Config) (*Room, error) {
	if cfg.FEN == "" {
		cfg.FEN = engine.StartFEN
	}
	if cfg.TC.Base <= 0 {
		return nil, errors.New("match: time control needs a base time")
	}
	if cfg.AIDepth == 0 {
		cfg.AIDepth = defaultAIDepth
	}
	pos, err := engine.ParseFEN(cfg.FEN)
	if err != nil {
		return nil, err
	}
	r := &Room{
		cfg:       cfg,
		actions:   make(chan Action, 16),
		done:      make(chan struct{}),
		pos:       pos,
		hashes:    []uint64{pos.Hash()},
		remaining: [2]time.Duration{cfg.TC.Base, cfg.TC.Base},
		status:    "playing",
		aiMoves:   make(chan engine.Move, 1),
	}
	for _, uci := range cfg.Moves {
		m, ok := pos.ParseUCI(uci)
		if !ok {
			return nil, errors.New("match: illegal move in restored game: " + uci)
		}
		pos.MakeMove(m)
		r.hashes = append(r.hashes, pos.Hash())
		r.moves = append(r.moves, uci)
		r.last = uci
	}
	for c, d := range cfg.Remaining {
		if d != 0 {
			r.remaining[c] = d
		}
	}
	if len(cfg.Moves) > 0 {
		// A crash between a game's last move and its "end" record: the
		// replayed position is already over, and Run reports it at once.
		r.checkEnd(pos.Side() ^ 1)
	}
	return r, nil
}

func (r *Room) view() GameView {
	return GameView{ID: r.cfg.ID, Config: r.cfg, Moves: r.moves, State: r.snapshot()}
}

// Do queues an action. It returns false once the room has finished.
func (r *Room) Do(a Action) bool {
	select {
	case <-r.done: // checked first: select picks randomly among ready cases
		return false
	default:
	}
	select {
	case r.actions <- a:
		return true
	case <-r.done:
		return false
	}
}

// Done is closed when Run returns.
func (r *Room) Done() <-chan struct{} { return r.done }

// Run is the room's event loop. It returns when the game ends or ctx is cancelled.
func (r *Room) Run(ctx context.Context) {
	defer close(r.done)
	r.turnStart = time.Now()
	flag := time.NewTimer(r.remaining[r.pos.Side()] + r.cfg.TC.Delay)
	defer flag.Stop()
	defer func() {
		if r.aiCancel != nil {
			r.aiCancel()
		}
	}()
	if r.cfg.Observer != nil && !r.cfg.Restored {
		r.cfg.Observer.Started(r.view())
	}
	defer func() {
		if r.cfg.Observer != nil && r.status != "aborted" { // aborted = server shutdown; the game resumes on restart
			r.cfg.Observer.Ended(r.view())
		}
	}()
	r.maybeStartAI(ctx)

	for r.status == "playing" {
		select {
		case <-ctx.Done():
			r.finish("aborted", "")
			r.broadcast()
			return
		case <-flag.C:
			r.flagFall()
		case m := <-r.aiMoves:
			r.aiCancel = nil
			r.applyMove(m)
		case a := <-r.actions:
			r.handle(a)
		}
		if r.status == "playing" {
			r.resetTimer(flag)
			r.maybeStartAI(ctx)
		}
	}
}

func (r *Room) handle(a Action) {
	switch a.Kind {
	case Join:
		r.out[a.Seat] = a.Out
		r.send(a.Seat, r.snapshot())
	case Leave:
		if r.out[a.Seat] == a.Out { // a stale connection must not detach a newer one
			r.out[a.Seat] = nil
		}
	case Watch:
		r.watchers = append(r.watchers, a.Out)
		s := r.snapshot()
		s.Legal = nil
		trySend(a.Out, s)
	case Unwatch:
		r.watchers = slices.DeleteFunc(r.watchers, func(w chan<- State) bool { return w == a.Out })
	case MoveAction:
		if a.Seat != r.pos.Side() {
			r.reject(a.Seat, "not your turn")
			return
		}
		m, ok := r.pos.ParseUCI(a.UCI)
		if !ok {
			r.reject(a.Seat, "illegal move "+a.UCI)
			return
		}
		if r.cfg.Observer != nil {
			if err := r.cfg.Observer.Validate(r.view(), a.UCI); err != nil {
				r.reject(a.Seat, err.Error())
				return
			}
		}
		r.applyMove(m)
	case Resign:
		r.finish("resign", winner(a.Seat^1))
		r.broadcast()
	case OfferDraw:
		if r.drawOffer != 0 && r.drawOffer != int(a.Seat)+1 { // counter-offer = agreement
			r.finish("agreed", "1/2-1/2")
		} else {
			r.drawOffer = int(a.Seat) + 1
		}
		r.broadcast()
	case AcceptDraw:
		if r.drawOffer == 0 || r.drawOffer == int(a.Seat)+1 {
			r.reject(a.Seat, "no draw offer to accept")
			return
		}
		r.finish("agreed", "1/2-1/2")
		r.broadcast()
	}
}

func (r *Room) applyMove(m engine.Move) {
	mover := r.pos.Side()
	r.remaining[mover] -= r.charged()
	if r.remaining[mover] <= 0 { // flag fell before the move arrived
		r.flagFall()
		return
	}
	r.remaining[mover] += r.cfg.TC.Inc
	r.turnStart = time.Now()

	r.pos.MakeMove(m)
	r.last = m.String()
	r.hashes = append(r.hashes, r.pos.Hash())
	r.moves = append(r.moves, r.last)
	if r.drawOffer != 0 && r.drawOffer != int(mover)+1 {
		r.drawOffer = 0 // moving instead of accepting declines the offer
	}

	r.checkEnd(mover)
	if r.cfg.Observer != nil {
		r.cfg.Observer.Moved(r.view())
	}
	r.broadcast()
}

// checkEnd finishes the game if mover's move ended it.
func (r *Room) checkEnd(mover engine.Color) {
	switch {
	case r.pos.IsCheckmate():
		r.finish("checkmate", winner(mover))
	case r.pos.IsStalemate():
		r.finish("stalemate", "1/2-1/2")
	case r.pos.InsufficientMaterial():
		r.finish("insufficient", "1/2-1/2")
	case r.repetitions() >= 3:
		r.finish("threefold", "1/2-1/2")
	case r.pos.Halfmove() >= 100:
		r.finish("fifty", "1/2-1/2")
	}
}

// repetitions counts how often the current position occurred since the last
// irreversible move (same side to move, so every second entry).
func (r *Room) repetitions() int {
	n, cur := 0, len(r.hashes)-1
	for i := cur; i >= 0 && i >= cur-r.pos.Halfmove(); i -= 2 {
		if r.hashes[i] == r.hashes[cur] {
			n++
		}
	}
	return n
}

func (r *Room) flagFall() {
	side := r.pos.Side()
	r.remaining[side] = 0
	// USCF-style: no win on time with only a bare king or a lone minor piece.
	if r.cannotMate(side ^ 1) {
		r.finish("timeout", "1/2-1/2")
	} else {
		r.finish("timeout", winner(side^1))
	}
	r.broadcast()
}

// ponytail: USCF-style "insufficient to win". FIDE is stricter (any possible mate wins, e.g. K+N vs K+P); switch if you follow FIDE.
func (r *Room) cannotMate(c engine.Color) bool {
	p := r.pos
	if p.Bitboard(c, engine.Pawn)|p.Bitboard(c, engine.Rook)|p.Bitboard(c, engine.Queen) != 0 {
		return false
	}
	minors := p.Bitboard(c, engine.Knight) | p.Bitboard(c, engine.Bishop)
	return minors&(minors-1) == 0
}

func (r *Room) resetTimer(t *time.Timer) {
	t.Stop()
	select { // drain a fire that raced with Stop
	case <-t.C:
	default:
	}
	t.Reset(r.remaining[r.pos.Side()] + r.cfg.TC.Delay - time.Since(r.turnStart))
}

// charged is the clock time used so far this turn: elapsed minus the delay.
func (r *Room) charged() time.Duration {
	return max(time.Since(r.turnStart)-r.cfg.TC.Delay, 0)
}

func (r *Room) maybeStartAI(ctx context.Context) {
	side := r.pos.Side()
	if !r.cfg.AI[side] || r.aiCancel != nil || r.status != "playing" {
		return
	}
	budget := r.remaining[side]/30 + r.cfg.TC.Inc
	if budget > 2*time.Second {
		budget = 2 * time.Second
	}
	actx, cancel := context.WithTimeout(ctx, budget)
	r.aiCancel = cancel
	pos := *r.pos // the search goroutine gets its own copy
	hist := append([]uint64(nil), r.hashes[:len(r.hashes)-1]...)
	depth, level, out := r.cfg.AIDepth, r.cfg.AILevel, r.aiMoves
	go func() {
		defer cancel()
		// Waiting for a slot keeps this side's clock running: under overload the
		// AI plays faster or loses on time instead of exhausting memory.
		var m engine.Move
		search := func(s *ai.Searcher) { m = s.Search(actx, &pos, depth, hist) }
		if level > 0 { // the level's own think time applies on top of the clock budget
			search = func(s *ai.Searcher) { m = s.SearchLevel(actx, &pos, ai.LevelOf(level), hist) }
		}
		if !ai.WithSlot(ctx, search) {
			return
		}
		if ctx.Err() == nil {
			out <- m // buffered 1: never blocks, the room reads it or is gone
		}
	}()
}

func (r *Room) finish(status, result string) {
	r.status, r.result = status, result
}

func winner(c engine.Color) string {
	if c == engine.White {
		return "1-0"
	}
	return "0-1"
}

func (r *Room) snapshot() State {
	rem := r.remaining
	if r.status == "playing" {
		rem[r.pos.Side()] -= r.charged()
	}
	s := State{
		FEN:     r.pos.FEN(),
		Turn:    r.pos.Side(),
		WhiteMs: max(rem[engine.White].Milliseconds(), 0),
		BlackMs: max(rem[engine.Black].Milliseconds(), 0),
		At:      time.Now().UnixMilli(),
		DelayMs: r.cfg.TC.Delay.Milliseconds(),
		Last:    r.last,
		Status:  r.status,
		Result:  r.result,
	}
	if r.drawOffer != 0 {
		s.DrawOffer = [2]string{"white", "black"}[r.drawOffer-1]
	}
	if r.status == "playing" {
		var ml engine.MoveList
		r.pos.GenerateLegal(&ml)
		s.Legal = make([]string, ml.Len())
		for i, m := range ml.Moves() {
			s.Legal[i] = m.String()
		}
	}
	return s
}

func (r *Room) broadcast() {
	s := r.snapshot()
	r.send(engine.White, s)
	r.send(engine.Black, s)
	s.Legal = nil // spectators can't move
	for _, w := range r.watchers {
		trySend(w, s)
	}
}

func (r *Room) reject(seat engine.Color, msg string) {
	s := r.snapshot()
	s.Err = msg
	r.send(seat, s)
}

// send never blocks the room. ponytail: a full buffer drops the update;
// every state is a full snapshot, so the next one (or a rejoin) catches up.
func (r *Room) send(seat engine.Color, s State) {
	if r.out[seat] != nil {
		trySend(r.out[seat], s)
	}
}

func trySend(out chan<- State, s State) {
	select {
	case out <- s:
	default:
	}
}
