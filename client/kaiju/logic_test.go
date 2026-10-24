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
	if mv, _ := s.Click(sq("a8")); mv != "a7a8q" {
		t.Fatalf("promotion should default to queen, got %q", mv)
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
