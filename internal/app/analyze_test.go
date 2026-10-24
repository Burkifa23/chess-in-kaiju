package app

import (
	"slices"
	"testing"

	"chessinkaiju/internal/match"
	"chessinkaiju/internal/network"
)

func TestAnalyzeGivenPosition(t *testing.T) {
	s, ctx := newServer(t)
	c := connect(t, s, ctx)
	c.hello("")
	c.send(network.Msg{T: "analyze", MS: 500, State: &match.State{FEN: "6k1/5ppp/8/8/8/8/5PPP/3R2K1 w - - 0 1"}})
	m := c.expect("analysis")
	if m.UCI != "d1d8" || m.Mate != 1 || len(m.PV) == 0 || m.PV[0] != "d1d8" || m.Depth < 1 {
		t.Fatalf("%+v", m)
	}
}

func TestAnalyzeCurrentGame(t *testing.T) {
	s, ctx := newServer(t)
	w := connect(t, s, ctx) // against the AI: analysis is refused in human games
	w.hello("")
	w.send(network.Msg{T: "queue", Mode: "ai", TC: "5+0"})
	w.start()
	w.send(network.Msg{T: "analyze", MS: 200})
	m := w.expect("analysis")
	legal := []string{"a2a3", "a2a4", "b2b3", "b2b4", "c2c3", "c2c4", "d2d3", "d2d4", "e2e3", "e2e4", "f2f3", "f2f4", "g2g3", "g2g4", "h2h3", "h2h4", "b1a3", "b1c3", "g1f3", "g1h3"}
	if !slices.Contains(legal, m.UCI) {
		t.Fatalf("hint %q is not a legal opening move", m.UCI)
	}
}

func TestAnalyzeErrors(t *testing.T) {
	s, ctx := newServer(t)
	c := connect(t, s, ctx)
	c.hello("")
	c.send(network.Msg{T: "analyze"}) // no fen and no game
	c.expect("error")
	c.send(network.Msg{T: "analyze", State: &match.State{FEN: "not a fen"}})
	c.expect("error")
	c.send(network.Msg{T: "analyze", State: &match.State{FEN: "7k/5Q2/6K1/8/8/8/8/8 b - - 0 1"}}) // stalemate: nothing to play
	c.expect("error")
}

func TestOneAnalysisAtATime(t *testing.T) {
	s, ctx := newServer(t)
	c := connect(t, s, ctx)
	c.hello("")
	req := network.Msg{T: "analyze", MS: 1000, State: &match.State{FEN: "r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1"}}
	c.send(req)
	c.send(req)
	got := []string{c.recv().T, c.recv().T}
	slices.Sort(got)
	if got[0] != "analysis" || got[1] != "error" {
		t.Fatalf("got %v, want one analysis and one error", got)
	}
}

// Review finding: engine help in a human-vs-human game is cheating, with or
// without a fen.
func TestAnalyzeRefusedInHumanGame(t *testing.T) {
	s, ctx := newServer(t)
	w, _ := pvpPair(t, s, ctx, "5+0")
	w.send(network.Msg{T: "analyze"})
	w.expect("error")
	w.send(network.Msg{T: "analyze", State: &match.State{FEN: "6k1/5ppp/8/8/8/8/5PPP/3R2K1 w - - 0 1"}})
	w.expect("error")
}

func TestAnalyzeAllowedAgainstAI(t *testing.T) {
	s, ctx := newServer(t)
	c := connect(t, s, ctx)
	c.hello("")
	c.send(network.Msg{T: "queue", Mode: "ai", TC: "5+0"})
	c.start()
	c.send(network.Msg{T: "analyze", MS: 100})
	for {
		if m := c.recv(); m.T == "analysis" {
			return
		} else if m.T == "error" {
			t.Fatalf("refused: %s", m.Msg)
		}
	}
}

// Review finding: fresh sessions could each hold a search slot and starve
// every AI game. Analysis now has its own small server-wide budget.
func TestAnalysisCapacityIsServerWide(t *testing.T) {
	s, ctx := newServer(t)
	n := cap(s.analyses) + 3
	clients := make([]*simClient, n)
	for i := range clients {
		clients[i] = connect(t, s, ctx)
		clients[i].hello("")
	}
	req := network.Msg{T: "analyze", MS: 1500, State: &match.State{FEN: "r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1"}}
	for _, c := range clients {
		c.send(req)
	}
	busy := 0
	for _, c := range clients {
		if m := c.recv(); m.T == "error" {
			busy++
		}
	}
	if busy != 3 {
		t.Fatalf("%d of %d refused, want exactly 3 over a capacity of %d", busy, n, cap(s.analyses))
	}
}

func TestAnalyzeSeveralLines(t *testing.T) {
	s, ctx := newServer(t)
	c := connect(t, s, ctx)
	c.hello("")
	c.send(network.Msg{T: "analyze", MS: 300, MultiPV: 3, State: &match.State{FEN: "r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1"}})
	m := c.expect("analysis")
	if len(m.Lines) != 3 || m.Lines[0].UCI != m.UCI {
		t.Fatalf("lines %+v best %q", m.Lines, m.UCI)
	}
	seen := map[string]bool{}
	for _, l := range m.Lines {
		if seen[l.UCI] || len(l.PV) == 0 || l.PV[0] != l.UCI {
			t.Fatalf("bad line %+v in %+v", l, m.Lines)
		}
		seen[l.UCI] = true
	}
}

// A finished position is refused up front, with or without multipv, not reported as a timeout.
func TestAnalyzeFinishedPosition(t *testing.T) {
	s, ctx := newServer(t)
	c := connect(t, s, ctx)
	c.hello("")
	for _, multi := range []int{0, 3} {
		c.send(network.Msg{T: "analyze", MS: 200, MultiPV: multi, State: &match.State{FEN: "7k/6Q1/6K1/8/8/8/8/8 b - - 0 1"}}) // checkmate
		if m := c.expect("error"); m.Msg != "game is over in that position" {
			t.Fatalf("multipv %d: %q", multi, m.Msg)
		}
	}
}
