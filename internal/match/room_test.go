package match

import (
	"context"
	"testing"
	"time"

	"chessinkaiju/internal/engine"
	"chessinkaiju/internal/engine/ai"
)

type harness struct {
	t    *testing.T
	room *Room
	out  [2]chan State
	done chan struct{}
}

// start runs a room with both seats attached and returns once each seat got
// its initial state.
func start(t *testing.T, cfg Config) *harness {
	t.Helper()
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, room: r, done: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); <-h.done })
	go func() { r.Run(ctx); close(h.done) }()
	for c := engine.White; c <= engine.Black; c++ {
		if cfg.AI[c] {
			continue
		}
		h.out[c] = make(chan State, 64)
		r.Do(Action{Kind: Join, Seat: c, Out: h.out[c]})
		h.next(c)
	}
	return h
}

func (h *harness) next(c engine.Color) State {
	h.t.Helper()
	select {
	case s := <-h.out[c]:
		return s
	case <-time.After(3 * time.Second):
		h.t.Fatalf("seat %d: no state", c)
		return State{}
	}
}

// play makes moves alternately and returns the last state white saw.
func (h *harness) play(moves ...string) State {
	h.t.Helper()
	var s State
	for i, m := range moves {
		seat := engine.Color(i % 2)
		h.room.Do(Action{Kind: MoveAction, Seat: seat, UCI: m})
		if s = h.next(seat); s.Err != "" {
			h.t.Fatalf("move %s: %s", m, s.Err)
		}
		if seat == engine.White {
			h.next(engine.Black)
		} else {
			s = h.next(engine.White)
		}
	}
	return s
}

var blitz = TimeControl{Base: time.Minute}

func TestScholarsMate(t *testing.T) {
	h := start(t, Config{TC: blitz})
	s := h.play("e2e4", "e7e5", "f1c4", "b8c6", "d1h5", "g8f6", "h5f7")
	if s.Status != "checkmate" || s.Result != "1-0" {
		t.Fatalf("status=%q result=%q", s.Status, s.Result)
	}
	select {
	case <-h.done:
	case <-time.After(time.Second):
		t.Fatal("Run did not return after game over")
	}
}

func TestRejectsIllegalAndOutOfTurnMoves(t *testing.T) {
	h := start(t, Config{TC: blitz})
	h.room.Do(Action{Kind: MoveAction, Seat: engine.White, UCI: "e2e5"})
	if s := h.next(engine.White); s.Err == "" {
		t.Fatal("illegal move accepted")
	}
	h.room.Do(Action{Kind: MoveAction, Seat: engine.Black, UCI: "e7e5"})
	if s := h.next(engine.Black); s.Err == "" {
		t.Fatal("out of turn move accepted")
	}
	s := h.play("e2e4")
	if s.Last != "e2e4" || s.Turn != engine.Black {
		t.Fatalf("last=%q turn=%d", s.Last, s.Turn)
	}
}

func TestStateListsLegalMoves(t *testing.T) {
	h := start(t, Config{TC: blitz})
	h.room.Do(Action{Kind: Join, Seat: engine.White, Out: h.out[engine.White]})
	if s := h.next(engine.White); len(s.Legal) != 20 {
		t.Fatalf("legal moves = %d, want 20", len(s.Legal))
	}
}

func TestFlagFall(t *testing.T) {
	h := start(t, Config{TC: TimeControl{Base: 80 * time.Millisecond}})
	s := h.next(engine.White)
	if s.Status != "timeout" || s.Result != "0-1" || s.WhiteMs != 0 {
		t.Fatalf("status=%q result=%q white=%d", s.Status, s.Result, s.WhiteMs)
	}
}

func TestFlagFallAgainstBareKingIsDraw(t *testing.T) {
	h := start(t, Config{FEN: "4k3/8/8/8/8/8/8/R3K3 w - - 0 1", TC: TimeControl{Base: 80 * time.Millisecond}})
	if s := h.next(engine.White); s.Status != "timeout" || s.Result != "1/2-1/2" {
		t.Fatalf("status=%q result=%q", s.Status, s.Result)
	}
}

func TestFischerIncrement(t *testing.T) {
	h := start(t, Config{TC: TimeControl{Base: time.Second, Inc: 500 * time.Millisecond}})
	s := h.play("e2e4")
	if s.WhiteMs < 1300 || s.WhiteMs > 1500 {
		t.Fatalf("white clock %dms after fast move with 500ms increment", s.WhiteMs)
	}
}

func TestThreefoldRepetition(t *testing.T) {
	h := start(t, Config{TC: blitz})
	s := h.play("g1f3", "g8f6", "f3g1", "f6g8", "g1f3", "g8f6", "f3g1", "f6g8")
	if s.Status != "threefold" || s.Result != "1/2-1/2" {
		t.Fatalf("status=%q result=%q", s.Status, s.Result)
	}
}

func TestFiftyMoveRule(t *testing.T) {
	h := start(t, Config{FEN: "4k3/8/8/8/8/8/8/R3K3 w - - 99 80", TC: blitz})
	if s := h.play("a1a2"); s.Status != "fifty" || s.Result != "1/2-1/2" {
		t.Fatalf("status=%q result=%q", s.Status, s.Result)
	}
}

func TestStalemate(t *testing.T) {
	h := start(t, Config{FEN: "7k/4Q3/6K1/8/8/8/8/8 w - - 0 1", TC: blitz})
	if s := h.play("e7f7"); s.Status != "stalemate" || s.Result != "1/2-1/2" {
		t.Fatalf("status=%q result=%q", s.Status, s.Result)
	}
}

func TestInsufficientMaterialAfterCapture(t *testing.T) {
	h := start(t, Config{FEN: "4k3/8/8/8/8/8/3r4/3NK3 w - - 0 1", TC: blitz})
	if s := h.play("e1d2"); s.Status != "insufficient" || s.Result != "1/2-1/2" {
		t.Fatalf("status=%q result=%q", s.Status, s.Result)
	}
}

func TestResign(t *testing.T) {
	h := start(t, Config{TC: blitz})
	h.room.Do(Action{Kind: Resign, Seat: engine.Black})
	if s := h.next(engine.White); s.Status != "resign" || s.Result != "1-0" {
		t.Fatalf("status=%q result=%q", s.Status, s.Result)
	}
}

func TestDrawAgreement(t *testing.T) {
	h := start(t, Config{TC: blitz})
	h.room.Do(Action{Kind: AcceptDraw, Seat: engine.White}) // nothing to accept
	if s := h.next(engine.White); s.Err == "" {
		t.Fatal("accepted a draw nobody offered")
	}
	h.room.Do(Action{Kind: OfferDraw, Seat: engine.White})
	if s := h.next(engine.Black); s.DrawOffer != "white" {
		t.Fatalf("black should see white's offer, got %q", s.DrawOffer)
	}
	h.next(engine.White)
	h.room.Do(Action{Kind: AcceptDraw, Seat: engine.White}) // own offer
	if s := h.next(engine.White); s.Err == "" {
		t.Fatal("accepted own draw offer")
	}
	h.room.Do(Action{Kind: AcceptDraw, Seat: engine.Black})
	if s := h.next(engine.White); s.Status != "agreed" || s.Result != "1/2-1/2" {
		t.Fatalf("status=%q result=%q", s.Status, s.Result)
	}
}

func TestReconnectGetsCurrentState(t *testing.T) {
	h := start(t, Config{TC: blitz})
	h.play("e2e4", "e7e5")
	h.room.Do(Action{Kind: Leave, Seat: engine.White, Out: h.out[engine.White]})
	again := make(chan State, 8)
	h.room.Do(Action{Kind: Join, Seat: engine.White, Out: again})
	select {
	case s := <-again:
		if s.FEN != "rnbqkbnr/pppp1ppp/8/4p3/4P3/8/PPPP1PPP/RNBQKBNR w KQkq e6 0 2" {
			t.Fatalf("fen %q", s.FEN)
		}
	case <-time.After(time.Second):
		t.Fatal("no state after rejoin")
	}
}

func TestAIReplies(t *testing.T) {
	h := start(t, Config{TC: blitz, AI: [2]bool{false, true}, AIDepth: 3})
	h.room.Do(Action{Kind: MoveAction, Seat: engine.White, UCI: "e2e4"})
	h.next(engine.White) // our own move echoed
	s := h.next(engine.White)
	if s.Turn != engine.White || s.Last == "" || s.Last == "e2e4" {
		t.Fatalf("AI did not reply: turn=%d last=%q", s.Turn, s.Last)
	}
}

func TestAIOnlyGameFinishes(t *testing.T) {
	r, err := New(Config{TC: TimeControl{Base: 2 * time.Second}, AI: [2]bool{true, true}, AIDepth: 2})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { r.Run(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("AI vs AI game never ended")
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	r, _ := New(Config{TC: blitz, AI: [2]bool{true, false}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run ignored cancellation")
	}
	if r.Do(Action{Kind: Resign, Seat: engine.Black}) {
		t.Fatal("Do succeeded on a finished room")
	}
}

// A connection that dropped must not detach the reconnected one.
func TestStaleLeaveIgnored(t *testing.T) {
	h := start(t, Config{TC: blitz})
	fresh := make(chan State, 8)
	h.room.Do(Action{Kind: Join, Seat: engine.White, Out: fresh})
	<-fresh
	h.room.Do(Action{Kind: Leave, Seat: engine.White, Out: h.out[engine.White]}) // old conn
	h.room.Do(Action{Kind: MoveAction, Seat: engine.White, UCI: "e2e4"})
	select {
	case <-fresh:
	case <-time.After(time.Second):
		t.Fatal("fresh connection was detached by a stale Leave")
	}
}

func TestCounterOfferAgreesDraw(t *testing.T) {
	h := start(t, Config{TC: blitz})
	h.room.Do(Action{Kind: OfferDraw, Seat: engine.White})
	h.next(engine.White)
	h.next(engine.Black)
	h.room.Do(Action{Kind: OfferDraw, Seat: engine.Black})
	if s := h.next(engine.White); s.Status != "agreed" {
		t.Fatalf("status %q", s.Status)
	}
}

// Review finding: every AI room searched concurrently with its own ~6 MB
// Searcher, so N `queue ai` connections meant N searches. They are capped.
func TestAISearchesAreBounded(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for range 4 * ai.SlotCap() {
		r, _ := New(Config{TC: TimeControl{Base: time.Minute}, AI: [2]bool{true, true}, AIDepth: 64})
		go r.Run(ctx)
	}
	time.Sleep(500 * time.Millisecond)
	if peak := ai.PeakSlots(); peak == 0 || peak > ai.SlotCap() {
		t.Fatalf("peak concurrent searches %d, cap %d", peak, ai.SlotCap())
	}
}

func TestDelayMoveWithinDelayCostsNothing(t *testing.T) {
	h := start(t, Config{TC: TimeControl{Base: time.Second, Delay: 500 * time.Millisecond}})
	s := h.play("e2e4")
	if s.WhiteMs != 1000 || s.DelayMs != 500 {
		t.Fatalf("white=%dms delay=%dms, want 1000/500", s.WhiteMs, s.DelayMs)
	}
}

func TestDelaySlowMoveChargesOnlyTheExcess(t *testing.T) {
	h := start(t, Config{TC: TimeControl{Base: time.Second, Delay: 100 * time.Millisecond}})
	time.Sleep(300 * time.Millisecond)
	s := h.play("e2e4")
	if s.WhiteMs < 750 || s.WhiteMs > 850 {
		t.Fatalf("white=%dms after a 300ms move with 100ms delay, want ~800", s.WhiteMs)
	}
}

func TestDelayFlagFallsAfterRemainingPlusDelay(t *testing.T) {
	begin := time.Now()
	h := start(t, Config{TC: TimeControl{Base: 80 * time.Millisecond, Delay: 150 * time.Millisecond}})
	s := h.next(engine.White)
	if s.Status != "timeout" {
		t.Fatalf("status %q", s.Status)
	}
	if el := time.Since(begin); el < 220*time.Millisecond {
		t.Fatalf("flag fell after %v, before base+delay (230ms)", el)
	}
}
