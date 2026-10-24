package app

import (
	"context"
	"testing"
	"time"

	"chessinkaiju/internal/accounts"
	"chessinkaiju/internal/match"
	"chessinkaiju/internal/network"
	"chessinkaiju/internal/store"
)

// Start a game, "crash" the server mid-game, restart it from the log, and
// reconnect both players with their old tokens: same position, same clocks,
// and the game goes on.
func TestCrashRecoveryRestoresGame(t *testing.T) {
	dir := t.TempDir()
	log1, _, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx1, crash := context.WithCancel(context.Background())
	s1 := New(Config{Observer: log1})
	w, b := pvpPair(t, s1, ctx1, "5+0")
	var last network.Msg
	for i, mv := range []string{"e2e4", "e7e5", "g1f3"} {
		mover := w
		if i%2 == 1 {
			mover = b
		}
		mover.send(network.Msg{T: "move", UCI: mv})
		w.expect("state")
		last = b.expect("state")
	}
	crash()
	s1.Wait()
	if err := log1.Close(); err != nil {
		t.Fatal(err)
	}
	w.conn.Close()
	b.conn.Close()

	log2, games, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer log2.Close()
	if len(games) != 1 {
		t.Fatalf("%d games recovered", len(games))
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	s2 := New(Config{Observer: log2})
	if n := s2.Restore(ctx2, games); n != 1 {
		t.Fatalf("restored %d", n)
	}

	b2 := connect(t, s2, ctx2)
	b2.hello(b.token)
	if b2.token != b.token {
		t.Fatal("token not recognised after restart")
	}
	if c := b2.expect("start").Color; c != "black" {
		t.Fatalf("rejoined as %q", c)
	}
	m := b2.expect("state")
	if m.FEN != last.FEN || m.Turn != 1 {
		t.Fatalf("restored %q turn %d, want %q", m.FEN, m.Turn, last.FEN)
	}
	if d := last.WhiteMs - m.WhiteMs; d < -50 || d > 50 {
		t.Fatalf("white clock %d -> %d", last.WhiteMs, m.WhiteMs)
	}
	w2 := connect(t, s2, ctx2)
	w2.hello(w.token)
	w2.expect("start")
	w2.expect("state")
	b2.send(network.Msg{T: "move", UCI: "b8c6"})
	if m := w2.expect("state"); m.Last != "b8c6" || m.Err != "" {
		t.Fatalf("play after recovery: %+v", m.State)
	}
}

// Review finding: one unrestorable game aborted the whole server start.
// It is now skipped (and logged); the good games still come back.
func TestRestoreSkipsBadGame(t *testing.T) {
	s := New(Config{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	games := []store.Game{
		{ID: "bad", TC: match.TimeControl{Base: time.Minute}, Seats: [2]string{"tokBad", "x"}, Moves: []string{"e2e5"}},
		{ID: "good", TC: match.TimeControl{Base: time.Minute}, Seats: [2]string{"tokGood", "y"}, Moves: []string{"e2e4"}},
	}
	if n := s.Restore(ctx, games); n != 1 {
		t.Fatalf("restored %d games, want 1", n)
	}
	c := connect(t, s, ctx)
	c.hello("tokGood")
	c.expect("start")
	if m := c.expect("state"); m.Last != "e2e4" {
		t.Fatalf("%+v", m.State)
	}
}

// A rated game interrupted by a crash finishes rated after the restart, and
// its players are still logged in when they reconnect with their tokens.
func TestRatedGameSurvivesCrash(t *testing.T) {
	dir := t.TempDir()
	db, err := accounts.OpenWithCost(dir+"/chess.db", 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	log1, _, _ := store.Open(dir)
	ctx1, crash := context.WithCancel(context.Background())
	s1 := New(Config{Observer: log1, Accounts: db})
	a, b := connect(t, s1, ctx1), connect(t, s1, ctx1)
	a.hello("")
	b.hello("")
	a.account("register", "alice", "password1")
	b.account("register", "bob", "password1")
	a.send(network.Msg{T: "queue", Mode: "pvp", TC: "5+0", Rated: true})
	a.expect("queued")
	b.send(network.Msg{T: "queue", Mode: "pvp", TC: "5+0", Rated: true})
	a.start()
	b.start()
	w, bl := a, b
	if a.color != "white" {
		w, bl = b, a
	}
	moves := []string{"e2e4", "e7e5", "f1c4", "b8c6", "d1h5", "g8f6"}
	for i, mv := range moves {
		mover := w
		if i%2 == 1 {
			mover = bl
		}
		mover.send(network.Msg{T: "move", UCI: mv})
		w.expect("state")
		bl.expect("state")
	}
	crash()
	s1.Wait()
	log1.Close()

	log2, games, _ := store.Open(dir)
	defer log2.Close()
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	s2 := New(Config{Observer: log2, Accounts: db})
	if n := s2.Restore(ctx2, games); n != 1 {
		t.Fatalf("restored %d", n)
	}
	w2 := connect(t, s2, ctx2)
	w2.hello(w.token)
	w2.expect("start")
	w2.expect("state")
	w2.send(network.Msg{T: "move", UCI: "h5f7"}) // mate
	w2.expect("state")
	if m := w2.expect("rating"); m.Rating <= 1500 {
		t.Fatalf("restored rated game did not update the rating: %+v", m)
	}
}
