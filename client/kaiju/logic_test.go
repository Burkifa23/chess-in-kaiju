package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestSquareGeometryRoundTrips(t *testing.T) {
	for _, flip := range []bool{false, true} {
		for sq := 0; sq < 64; sq++ {
			x, z := SquareCenter(sq, flip)
			got, ok := SquareAt(x+0.3*SquareSize, z-0.3*SquareSize, flip)
			if !ok || got != sq {
				t.Fatalf("flip=%v sq=%d -> (%v,%v) -> %d,%v", flip, sq, x, z, got, ok)
			}
		}
	}
	if _, ok := SquareAt(5*SquareSize, 0, false); ok {
		t.Fatal("point off the board mapped to a square")
	}
}

func TestWhiteSeesA1NearLeft(t *testing.T) {
	// Camera looks from +Z toward -Z, so white's a1 is near (+z) and left (-x).
	x, z := SquareCenter(0, false)
	if x >= 0 || z <= 0 {
		t.Fatalf("a1 at (%v,%v)", x, z)
	}
	if fx, fz := SquareCenter(0, true); fx <= 0 || fz >= 0 {
		t.Fatalf("flipped a1 at (%v,%v)", fx, fz)
	}
}

func TestParsePlacement(t *testing.T) {
	b, err := ParsePlacement("rnbqkbnr/pppppppp/8/8/4P3/8/PPPP1PPP/RNBQKBNR b KQkq e3 0 1")
	if err != nil {
		t.Fatal(err)
	}
	if b[4] != 'K' || b[60] != 'k' || b[28] != 'P' || b[12] != 0 {
		t.Fatalf("e1=%q e8=%q e4=%q e2=%q", b[4], b[60], b[28], b[12])
	}
	for _, bad := range []string{"", "8/8/8 w - - 0 1", "9/8/8/8/8/8/8/8 w - - 0 1", "x7/8/8/8/8/8/8/8 w - - 0 1"} {
		if _, err := ParsePlacement(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestSelectorClickFlow(t *testing.T) {
	var s Selector
	s.SetLegal([]string{"e2e4", "e2e3", "g1f3", "a7a8q", "a7a8n"})
	sq := func(n string) int { return int(n[1]-'1')*8 + int(n[0]-'a') }

	if _, ok := s.Click(sq("e4")); ok || s.Selected() != -1 {
		t.Fatal("empty square with no moves should not select")
	}
	s.Click(sq("e2"))
	if s.Selected() != sq("e2") || len(s.Targets()) != 2 {
		t.Fatalf("selected=%d targets=%v", s.Selected(), s.Targets())
	}
	if _, ok := s.Click(sq("h5")); ok || s.Selected() != -1 {
		t.Fatal("clicking a non-target should clear the selection")
	}
	s.Click(sq("e2"))
	s.Click(sq("g1")) // switch to another movable piece
	if s.Selected() != sq("g1") {
		t.Fatal("did not switch selection")
	}
	if mv, ok := s.Click(sq("f3")); !ok || mv != "g1f3" {
		t.Fatalf("got %q %v", mv, ok)
	}
	s.Click(sq("a7"))
	if mv, ok := s.Click(sq("a8")); ok || !s.Promoting() {
		t.Fatalf("two promotions should open the picker, got %q %v", mv, ok)
	}
	if _, ok := s.Promote('b'); ok {
		t.Fatal("promoted to a piece with no legal move")
	}
	if mv, ok := s.Promote('n'); !ok || mv != "a7a8n" || s.Promoting() || s.Selected() != -1 {
		t.Fatalf("got %q %v promoting=%v", mv, ok, s.Promoting())
	}
	s.Click(sq("a7"))
	s.Click(sq("a8"))
	if s.Click(sq("h5")); s.Promoting() {
		t.Fatal("a click elsewhere should cancel the picker")
	}
	s.SetLegal([]string{"b7b8q"}) // a single promotion move needs no picker
	s.Click(sq("b7"))
	if mv, ok := s.Click(sq("b8")); !ok || mv != "b7b8q" {
		t.Fatalf("got %q %v", mv, ok)
	}
	s.SetLegal(nil) // not our turn
	if _, ok := s.Click(sq("e2")); ok || s.Selected() != -1 {
		t.Fatal("selected with no legal moves")
	}
}

func TestBackoff(t *testing.T) {
	want := []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 8 * time.Second}
	for i, w := range want {
		if got := Backoff(i); got != w {
			t.Fatalf("Backoff(%d) = %v, want %v", i, got, w)
		}
	}
}

// fakeServer accepts connections and hands each one's decoded lines to fn.
func fakeServer(t *testing.T, fn func(c net.Conn, r *bufio.Reader)) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go fn(c, bufio.NewReader(c))
		}
	}()
	return ln.Addr().String()
}

func readMsg(r *bufio.Reader) Msg {
	var m Msg
	line, _ := r.ReadBytes('\n')
	json.Unmarshal(line, &m)
	return m
}

func TestClientReconnectsWithToken(t *testing.T) {
	hellos := make(chan string, 4)
	var conns atomic.Int32
	addr := fakeServer(t, func(c net.Conn, r *bufio.Reader) {
		n := conns.Add(1)
		hello := readMsg(r)
		hellos <- hello.Token
		c.Write([]byte(`{"t":"welcome","token":"tok1"}` + "\n"))
		if n == 1 {
			c.Close() // drop the first connection
			return
		}
		c.Write([]byte(`{"t":"ping"}` + "\n"))
		if m := readMsg(r); m.T != "pong" {
			t.Errorf("client answered ping with %q", m.T)
		}
		c.Write([]byte(`{"t":"state","fen":"8/8/8/8/8/8/8/8 w - - 0 1","status":"playing"}` + "\n"))
	})

	cl := NewClient(addr)
	cl.backoff = func(int) time.Duration { return 10 * time.Millisecond }
	go cl.Run()
	defer cl.Stop()

	if tok := <-hellos; tok != "" {
		t.Fatalf("first hello had token %q", tok)
	}
	if tok := <-hellos; tok != "tok1" {
		t.Fatalf("reconnect hello token %q, want tok1", tok)
	}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case m := <-cl.Inbox:
			if m.T == "state" {
				if m.Status != "playing" {
					t.Fatalf("state %+v", m)
				}
				return
			}
		case <-deadline:
			t.Fatal("no state delivered")
		}
	}
}

// Review finding: after a server restart the old token is unknown and the
// client must be told its game is gone.
func TestClientReportsLostSession(t *testing.T) {
	var conns atomic.Int32
	addr := fakeServer(t, func(c net.Conn, r *bufio.Reader) {
		n := conns.Add(1)
		readMsg(r)
		c.Write([]byte(fmt.Sprintf(`{"t":"welcome","token":"tok%d"}`+"\n", n))) // a fresh token each time
		if n == 1 {
			c.Close()
			return
		}
		time.Sleep(time.Second)
	})
	cl := NewClient(addr)
	cl.backoff = func(int) time.Duration { return 10 * time.Millisecond }
	go cl.Run()
	defer cl.Stop()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case m := <-cl.Inbox:
			if m.T == "session_lost" {
				return
			}
		case <-deadline:
			t.Fatal("no session_lost after reconnect got a new token")
		}
	}
}

// Review finding: a half-open connection (server silent, no pings) must be
// detected, reported offline, and retried.
func TestClientDropsSilentServer(t *testing.T) {
	addr := fakeServer(t, func(c net.Conn, r *bufio.Reader) {
		readMsg(r)
		c.Write([]byte(`{"t":"welcome","token":"t"}` + "\n"))
		time.Sleep(5 * time.Second) // then nothing: no pings
	})
	cl := NewClient(addr)
	cl.timeout = 150 * time.Millisecond
	cl.backoff = func(int) time.Duration { return time.Hour }
	go cl.Run()
	defer cl.Stop()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case m := <-cl.Inbox:
			if m.T == "offline" {
				return
			}
		case <-deadline:
			t.Fatal("silent server never detected")
		}
	}
}

// A restarted client rejoins its game: the token survives in a file.
func TestClientPersistsToken(t *testing.T) {
	hellos := make(chan string, 4)
	addr := fakeServer(t, func(c net.Conn, r *bufio.Reader) {
		hellos <- readMsg(r).Token
		c.Write([]byte(`{"t":"welcome","token":"saved1"}` + "\n"))
		time.Sleep(time.Second)
	})
	file := filepath.Join(t.TempDir(), "session.token")

	first := NewClient(addr)
	first.TokenFile = file
	go first.Run()
	if tok := <-hellos; tok != "" {
		t.Fatalf("first run sent token %q", tok)
	}
	waitFor(t, func() bool { b, _ := os.ReadFile(file); return string(b) == "saved1" })
	first.Stop()

	second := NewClient(addr)
	second.TokenFile = file
	go second.Run()
	defer second.Stop()
	if tok := <-hellos; tok != "saved1" {
		t.Fatalf("restarted client sent %q, want the saved token", tok)
	}
}

func TestNewTokenReplacesSavedOne(t *testing.T) {
	file := filepath.Join(t.TempDir(), "session.token")
	os.WriteFile(file, []byte("old"), 0o600)
	addr := fakeServer(t, func(c net.Conn, r *bufio.Reader) {
		readMsg(r)
		c.Write([]byte(`{"t":"welcome","token":"fresh"}` + "\n"))
		time.Sleep(time.Second)
	})
	cl := NewClient(addr)
	cl.TokenFile = file
	go cl.Run()
	defer cl.Stop()
	waitFor(t, func() bool { b, _ := os.ReadFile(file); return string(b) == "fresh" })
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("condition not reached")
}

func TestMenu(t *testing.T) {
	m := NewMenu("10+0")
	if m.TC() != "10+0" || len(m.Presets) != 5 {
		t.Fatalf("tc=%q presets=%v", m.TC(), m.Presets)
	}
	m.Select(4)
	if m.TC() != "5+0d3" {
		t.Fatalf("tc=%q", m.TC())
	}
	m.Select(99) // out of range is ignored
	if m.TC() != "5+0d3" {
		t.Fatalf("tc=%q", m.TC())
	}
	if c := NewMenu("7+7"); c.TC() != "7+7" || len(c.Presets) != 6 {
		t.Fatalf("a custom KAIJU_CHESS_TC should be offered too: %v", c.Presets)
	}
	for _, c := range []struct {
		color, queued, status string
		over                  bool
		want                  Screen
	}{
		{"", "", "", false, ScreenMenu},
		{"", "pvp", "", false, ScreenWaiting},
		{"white", "ai", "playing", false, ScreenGame},
		{"", "", "checkmate", true, ScreenOver},
	} {
		if got := ScreenFor(c.color, c.queued, c.over); got != c.want {
			t.Errorf("%+v: got %v", c, got)
		}
	}
}

func TestClocksInterpolateAndSkipDelay(t *testing.T) {
	s := Msg{Status: "playing", Turn: 1, WhiteMs: 60000, BlackMs: 30000, DelayMs: 2000}
	if w, b := Clocks(s, 5*time.Second); w != 60000 || b != 27000 {
		t.Fatalf("w=%d b=%d", w, b)
	}
	if _, b := Clocks(s, time.Minute); b != 0 {
		t.Fatalf("clock went negative: %d", b)
	}
	s.Status = "timeout"
	if _, b := Clocks(s, 5*time.Second); b != 30000 {
		t.Fatal("a finished game's clocks must not run")
	}
	if ClockText(65000) != "1:05" || ClockText(0) != "0:00" {
		t.Fatal(ClockText(65000))
	}
}

func TestGameOverText(t *testing.T) {
	for _, c := range []struct{ status, result, head, reason string }{
		{"checkmate", "1-0", "White wins", "checkmate"},
		{"timeout", "0-1", "Black wins", "on time"},
		{"resign", "1-0", "White wins", "by resignation"},
		{"agreed", "1/2-1/2", "Draw", "by agreement"},
		{"fifty", "1/2-1/2", "Draw", "fifty-move rule"},
		{"aborted", "", "Game interrupted", "the server stopped; it resumes when you reconnect"},
	} {
		if h, r := GameOverText(c.status, c.result); h != c.head || r != c.reason {
			t.Errorf("%s %s: got %q %q", c.status, c.result, h, r)
		}
	}
}

func TestInCheck(t *testing.T) {
	for _, c := range []struct {
		fen   string
		white bool
		want  bool
	}{
		{"rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w", true, false},
		{"rnb1kbnr/pppp1ppp/8/4p3/6Pq/5P2/PPPPP2P/RNBQKBNR w", true, true}, // fool's mate: queen on the diagonal
		{"4k3/8/8/8/8/8/4R3/4K3 b", false, true},                           // rook on the file
		{"4k3/4p3/8/8/8/8/4R3/4K3 b", false, false},                        // blocked
		{"4k3/8/5N2/8/8/8/8/4K3 b", false, true},                           // knight
		{"4k3/3P4/8/8/8/8/8/4K3 b", false, true},                           // white pawn attacks up
		{"4k3/8/8/8/8/8/3p4/4K3 w", true, true},                            // black pawn attacks down
		{"4k3/8/8/8/8/8/8/R3K3 b", false, false},
	} {
		b, err := ParsePlacement(c.fen)
		if err != nil {
			t.Fatal(err)
		}
		if got := InCheck(b, c.white); got != c.want {
			t.Errorf("%s white=%v: got %v", c.fen, c.white, got)
		}
	}
}

func TestMoveEvent(t *testing.T) {
	start := Msg{FEN: "4k3/8/8/3p4/4P3/8/8/R3K3 w - - 0 1", Status: "playing"}
	for _, c := range []struct {
		fen, last, status string
		want              Sound
	}{
		{"4k3/8/8/3p4/4P3/8/8/3RK3 b - - 1 1", "a1d1", "playing", SoundMove},
		{"4k3/8/8/3P4/8/8/8/R3K3 b - - 0 1", "e4d5", "playing", SoundCapture},
		{"R3k3/8/8/3p4/4P3/8/8/4K3 b - - 1 1", "a1a8", "playing", SoundCheck},
		{"R3k3/8/8/3p4/4P3/8/8/4K3 b - - 1 1", "a1a8", "checkmate", SoundOver},
		{"4k3/8/8/3p4/4P3/8/8/R3K3 w - - 0 1", "", "resign", SoundOver},
		{"R3k3/8/8/3p4/4P3/8/8/4K3 b - - 1 1", "a1a8", "playing", SoundCheck},
	} {
		cur := Msg{FEN: c.fen, Last: c.last, Status: c.status, Turn: 1}
		if got := MoveEvent(start, cur); got != c.want {
			t.Errorf("%s: got %v want %v", c.last, got, c.want)
		}
	}
	// After ...b7b5 the en-passant field "b6" must not be read as "black to move".
	ep := Msg{FEN: "4k3/8/8/1p6/8/8/8/2q1K3 w - b6 0 2", Last: "b7b5", Status: "playing", Turn: 0}
	if got := MoveEvent(Msg{FEN: "4k3/1p6/8/8/8/8/8/2q1K3 b - - 0 1", Status: "playing"}, ep); got != SoundCheck {
		t.Errorf("check after a b-pawn double step: got %v", got)
	}
	if MoveEvent(Msg{}, start) != SoundNone {
		t.Error("the first state (start or reconnect) is not a move")
	}
	if MoveEvent(start, start) != SoundNone {
		t.Error("a repeated state (clock update, draw offer) is not a move")
	}
}

func TestCaptured(t *testing.T) {
	prev, _ := ParsePlacement("4k3/8/8/3pP3/8/8/8/4K3 w")
	if sq, ch, ok := Captured(prev, "e5d6"); !ok || ch != 'p' || sq != squareOf("d5") {
		t.Fatalf("en passant: %d %q %v", sq, ch, ok)
	}
	if sq, ch, ok := Captured(prev, "e1d2"); ok {
		t.Fatalf("quiet move captured %d %q", sq, ch)
	}
	prev, _ = ParsePlacement("4k3/8/8/3p4/4P3/8/8/4K3 w")
	if sq, ch, ok := Captured(prev, "e4d5"); !ok || ch != 'p' || sq != squareOf("d5") {
		t.Fatalf("capture: %d %q %v", sq, ch, ok)
	}
}

func TestLowTime(t *testing.T) {
	if !LowTime(10500, 9900) || LowTime(9900, 9800) || LowTime(20000, 15000) {
		t.Fatal("LowTime should fire once, when the clock crosses 10 s")
	}
}

func TestEase(t *testing.T) {
	if Ease(0) != 0 || Ease(1) != 1 || Ease(-1) != 0 || Ease(2) != 1 {
		t.Fatal("Ease must clamp to [0,1] with fixed ends")
	}
	for x := float32(0); x < 1; x += 0.05 {
		if Ease(x+0.05) < Ease(x) {
			t.Fatalf("not monotonic at %v", x)
		}
	}
	if Ease(0.5) <= 0.5 {
		t.Fatal("should ease out: past halfway at half time")
	}
}
