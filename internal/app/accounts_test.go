package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"chessinkaiju/internal/accounts"
	"chessinkaiju/internal/network"
)

func accountsServer(t *testing.T) (*Server, context.Context) {
	t.Helper()
	st, err := accounts.OpenWithCost(filepath.Join(t.TempDir(), "chess.db"), 1000) // fast hashes: these tests are about the protocol
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(Config{AIDepth: 2, Accounts: st})
	go s.Matchmake(ctx)
	return s, ctx
}

func (c *simClient) account(t string, name, pw string) network.Msg {
	c.t.Helper()
	c.send(network.Msg{T: t, Name: name, Password: pw})
	m := c.recv()
	if m.T == "account" {
		c.token = m.Token // login rotates the token
	}
	return m
}

func TestRegisterAndLoginOverTheWire(t *testing.T) {
	s, ctx := accountsServer(t)
	a := connect(t, s, ctx)
	a.hello("")
	if m := a.account("register", "alice", "password1"); m.T != "account" || m.Name != "alice" || m.Rating != 1500 {
		t.Fatalf("%+v", m)
	}
	b := connect(t, s, ctx)
	b.hello("")
	if m := b.account("register", "ALICE", "password1"); m.T != "error" {
		t.Fatalf("duplicate name: %+v", m)
	}
	if m := b.account("login", "alice", "nope-nope"); m.T != "error" {
		t.Fatalf("wrong password: %+v", m)
	}
	if m := b.account("login", "alice", "password1"); m.T != "account" || m.Name != "alice" {
		t.Fatalf("%+v", m)
	}
}

func TestAccountsDisabledWithoutStore(t *testing.T) {
	s, ctx := newServer(t)
	c := connect(t, s, ctx)
	c.hello("")
	if m := c.account("register", "alice", "password1"); m.T != "error" {
		t.Fatalf("%+v", m)
	}
}

func TestLoginAttemptsAreRateLimited(t *testing.T) {
	s, ctx := accountsServer(t)
	c := connect(t, s, ctx)
	c.hello("")
	var last network.Msg
	for range loginBurst + 1 {
		last = c.account("login", "nobody", "password1")
	}
	if last.T != "error" || !strings.Contains(last.Msg, "too many") {
		t.Fatalf("after %d bad logins: %+v", loginBurst+1, last)
	}
}

func TestRatedQueueNeedsLogin(t *testing.T) {
	s, ctx := accountsServer(t)
	c := connect(t, s, ctx)
	c.hello("")
	c.send(network.Msg{T: "queue", Mode: "pvp", TC: "5+0", Rated: true})
	c.expect("error")
}

func TestRatedGameEndToEnd(t *testing.T) {
	s, ctx := accountsServer(t)
	a, b := connect(t, s, ctx), connect(t, s, ctx)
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
	for i, mv := range []string{"e2e4", "e7e5", "f1c4", "b8c6", "d1h5", "g8f6", "h5f7"} {
		mover := w
		if i%2 == 1 {
			mover = bl
		}
		mover.send(network.Msg{T: "move", UCI: mv})
		w.expect("state")
		bl.expect("state")
	}
	if m := w.expect("rating"); m.Rating <= 1500 {
		t.Fatalf("winner's new rating %v", m.Rating)
	}
	if m := bl.expect("rating"); m.Rating >= 1500 {
		t.Fatalf("loser's new rating %v", m.Rating)
	}

	w.send(network.Msg{T: "history"})
	h := w.expect("history")
	if len(h.Games) != 1 || !h.Games[0].Rated || h.Games[0].Result != "1-0" {
		t.Fatalf("history %+v", h.Games)
	}
	w.send(network.Msg{T: "game", GameID: h.Games[0].ID})
	if g := w.expect("game"); !strings.Contains(g.PGN, "Qxf7#") {
		t.Fatalf("pgn %q", g.PGN)
	}
	w.send(network.Msg{T: "leaderboard"})
	if lb := w.expect("leaderboard"); len(lb.Players) != 2 || lb.Players[0].Rating <= lb.Players[1].Rating {
		t.Fatalf("leaderboard %+v", lb.Players)
	}
}

func TestRatedAndUnratedQueuesAreSeparate(t *testing.T) {
	s, ctx := accountsServer(t)
	a, b := connect(t, s, ctx), connect(t, s, ctx)
	a.hello("")
	b.hello("")
	a.account("register", "alice", "password1")
	a.send(network.Msg{T: "queue", Mode: "pvp", TC: "5+0", Rated: true})
	a.expect("queued")
	b.send(network.Msg{T: "queue", Mode: "pvp", TC: "5+0"}) // guest, unrated
	b.expect("queued")
	select {
	case <-time.After(300 * time.Millisecond):
	}
	a.send(network.Msg{T: "history"}) // still alive and not in a game
	a.expect("history")
}

// Review finding: two sessions of one account could be paired against each
// other in the rated queue.
func TestSameAccountIsNeverPairedWithItself(t *testing.T) {
	s, ctx := accountsServer(t)
	a, b := connect(t, s, ctx), connect(t, s, ctx)
	a.hello("")
	b.hello("")
	a.account("register", "alice", "password1")
	b.account("login", "alice", "password1")
	a.send(network.Msg{T: "queue", Mode: "pvp", TC: "5+0", Rated: true})
	a.expect("queued")
	b.send(network.Msg{T: "queue", Mode: "pvp", TC: "5+0", Rated: true})
	if m := b.recv(); m.T != "error" {
		t.Fatalf("second session of the same account got %q", m.T)
	}
}

// Review finding: login kept the guest token (session fixation) and was
// allowed while queued or playing.
func TestLoginRotatesTokenAndIsRefusedWhileBusy(t *testing.T) {
	s, ctx := accountsServer(t)
	a := connect(t, s, ctx)
	a.hello("")
	guest := a.token
	m := a.account("register", "alice", "password1")
	if m.Token == "" || m.Token == guest {
		t.Fatalf("token not rotated: %q", m.Token)
	}
	old := connect(t, s, ctx)
	old.hello(guest)
	if old.token == guest {
		t.Fatal("the pre-login token still opens the session")
	}
	a.send(network.Msg{T: "queue", Mode: "pvp", TC: "5+0"})
	a.expect("queued")
	if m := a.account("login", "alice", "password1"); m.T != "error" {
		t.Fatalf("login while queued: %+v", m)
	}
}

func TestGameReplyHasMovesAndNames(t *testing.T) {
	s, ctx := accountsServer(t)
	a, b := connect(t, s, ctx), connect(t, s, ctx)
	a.hello("")
	b.hello("")
	a.account("register", "alice", "password1")
	b.account("register", "bob", "password1")
	a.send(network.Msg{T: "queue", Mode: "pvp", TC: "5+0"})
	a.expect("queued")
	b.send(network.Msg{T: "queue", Mode: "pvp", TC: "5+0"})
	a.start()
	b.start()
	w := a
	if a.color != "white" {
		w = b
	}
	w.send(network.Msg{T: "resign"})
	a.expect("state")
	b.expect("state")
	w.send(network.Msg{T: "history"})
	h := w.expect("history")
	w.send(network.Msg{T: "game", GameID: h.Games[0].ID})
	g := w.expect("game")
	if g.State == nil || g.FEN == "" || g.White == "" || g.Black == "" {
		t.Fatalf("game reply %+v", g)
	}
	// A client without a chess engine replays by stepping through positions.
	if len(g.FENs) != len(g.Moves)+1 || g.FENs[0] != g.FEN {
		t.Fatalf("%d positions for %d moves", len(g.FENs), len(g.Moves))
	}
}

// A client reconnecting with a logged-in token must learn it is still logged in.
func TestWelcomeNamesTheAccount(t *testing.T) {
	s, ctx := accountsServer(t)
	a := connect(t, s, ctx)
	a.hello("")
	a.account("register", "alice", "password1")
	b := connect(t, s, ctx)
	b.send(network.Msg{T: "hello", Token: a.token})
	if w := b.expect("welcome"); w.Name != "alice" || w.Rating != 1500 {
		t.Fatalf("welcome %+v", w)
	}
}
