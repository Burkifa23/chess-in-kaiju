package match

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"chessinkaiju/internal/engine"
)

// recorder logs observer calls to a channel (rooms call it from their own goroutine).
type recorder struct {
	events chan string
	veto   string
}

func newRecorder() *recorder { return &recorder{events: make(chan string, 100)} }

func (r *recorder) Started(g GameView) { r.events <- "start " + g.ID }
func (r *recorder) Validate(g GameView, uci string) error {
	if uci == r.veto {
		return errors.New("vetoed " + uci)
	}
	return nil
}
func (r *recorder) Moved(g GameView) {
	r.events <- fmt.Sprintf("move %s %d", g.Moves[len(g.Moves)-1], len(g.Moves))
}
func (r *recorder) Ended(g GameView) {
	r.events <- "end " + g.State.Status + " " + strings.Join(g.Moves, ",")
}

func (r *recorder) drain(t *testing.T, n int) []string {
	t.Helper()
	var got []string
	for range n {
		select {
		case e := <-r.events:
			got = append(got, e)
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d events: %v", len(got), got)
		}
	}
	return got
}

func TestObserverSeesLifecycle(t *testing.T) {
	rec := newRecorder()
	h := start(t, Config{ID: "g1", TC: blitz, Observer: rec})
	h.play("e2e4", "e7e5", "f1c4", "b8c6", "d1h5", "g8f6", "h5f7")
	got := rec.drain(t, 9)
	want := []string{"start g1", "move e2e4 1", "move e7e5 2", "move f1c4 3", "move b8c6 4", "move d1h5 5", "move g8f6 6", "move h5f7 7",
		"end checkmate e2e4,e7e5,f1c4,b8c6,d1h5,g8f6,h5f7"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
}

func TestObserverVetoRejectsMove(t *testing.T) {
	rec := newRecorder()
	rec.veto = "e2e4"
	h := start(t, Config{TC: blitz, Observer: rec})
	h.room.Do(Action{Kind: MoveAction, Seat: engine.White, UCI: "e2e4"})
	s := h.next(engine.White)
	if s.Err != "vetoed e2e4" || s.FEN != engine.StartFEN {
		t.Fatalf("err=%q fen=%q", s.Err, s.FEN)
	}
	if s := h.play("d2d4"); s.Last != "d2d4" {
		t.Fatalf("next move not accepted: %+v", s)
	}
}

func TestObserverDoesNotValidateAIMoves(t *testing.T) {
	rec := newRecorder()
	rec.veto = "*" // would veto nothing real; AI moves must not even be asked
	h := start(t, Config{TC: blitz, AI: [2]bool{false, true}, AIDepth: 2, Observer: rec})
	h.room.Do(Action{Kind: MoveAction, Seat: engine.White, UCI: "e2e4"})
	h.next(engine.White)
	if s := h.next(engine.White); s.Turn != engine.White {
		t.Fatal("AI did not move")
	}
}

func TestRestoreReplaysMovesClocksAndHistory(t *testing.T) {
	rec := newRecorder()
	shuffle := []string{"g1f3", "g8f6", "f3g1", "f6g8"}
	h := start(t, Config{TC: blitz, Moves: shuffle, Remaining: [2]time.Duration{50 * time.Second, 40 * time.Second}, Restored: true, Observer: rec})
	h.room.Do(Action{Kind: Join, Seat: engine.White, Out: h.out[engine.White]})
	s := h.next(engine.White)
	if s.FEN != "rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 4 3" || s.WhiteMs > 50000 || s.WhiteMs < 49000 || s.BlackMs != 40000 {
		t.Fatalf("restored fen=%q white=%d black=%d", s.FEN, s.WhiteMs, s.BlackMs)
	}
	// The replayed history counts toward threefold: start, after 4, after 8 plies.
	if s := h.play(shuffle...); s.Status != "threefold" {
		t.Fatalf("status %q: replayed moves missing from repetition history", s.Status)
	}
	if e := <-rec.events; strings.HasPrefix(e, "start") {
		t.Fatal("restored room reported Started again")
	}
}

func TestRestoreRejectsIllegalMoves(t *testing.T) {
	if _, err := New(Config{TC: blitz, Moves: []string{"e2e5"}}); err == nil {
		t.Fatal("accepted an illegal replay")
	}
}

func TestMultiFirstVetoWins(t *testing.T) {
	a, b := newRecorder(), newRecorder()
	b.veto = "e2e4"
	m := Multi(a, b)
	if err := m.Validate(GameView{}, "e2e4"); err == nil {
		t.Fatal("veto lost")
	}
	m.Started(GameView{ID: "x"})
	if <-a.events != "start x" || <-b.events != "start x" {
		t.Fatal("not fanned out")
	}
}

// Review finding: a crash between the final move and its "end" record
// restored a mated position as a live game.
func TestRestoredFinishedGameEndsAtOnce(t *testing.T) {
	rec := newRecorder()
	r, err := New(Config{TC: blitz, Restored: true, Observer: rec,
		Moves: []string{"e2e4", "e7e5", "f1c4", "b8c6", "d1h5", "g8f6", "h5f7"}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { r.Run(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("finished game kept running")
	}
	if e := <-rec.events; !strings.HasPrefix(e, "end checkmate") {
		t.Fatalf("event %q", e)
	}
}
