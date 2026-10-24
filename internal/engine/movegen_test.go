package engine

import "testing"

// Node counts from https://www.chessprogramming.org/Perft_Results
var perftCases = []struct {
	name  string
	fen   string
	nodes []uint64 // index i = depth i+1
}{
	{"start", StartFEN, []uint64{20, 400, 8902, 197281, 4865609}},
	{"kiwipete", "r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1", []uint64{48, 2039, 97862, 4085603}},
	{"pos3", "8/2p5/3p4/KP5r/1R3p1k/8/4P1P1/8 w - - 0 1", []uint64{14, 191, 2812, 43238, 674624}},
	{"pos4", "r3k2r/Pppp1ppp/1b3nbN/nP6/BBP1P3/q4N2/Pp1P2PP/R2Q1RK1 w kq - 0 1", []uint64{6, 264, 9467, 422333}},
	{"pos5", "rnbq1k1r/pp1Pbppp/2p5/8/2B5/8/PPP1NnPP/RNBQK2R w KQ - 1 8", []uint64{44, 1486, 62379, 2103487}},
}

func TestPerft(t *testing.T) {
	for _, tc := range perftCases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := ParseFEN(tc.fen)
			if err != nil {
				t.Fatal(err)
			}
			for i, want := range tc.nodes {
				if testing.Short() && want > 500000 {
					break
				}
				if got := Perft(p, i+1); got != want {
					t.Fatalf("depth %d: got %d want %d", i+1, got, want)
				}
			}
		})
	}
}

// Every make/unmake must restore the position exactly and keep the
// incremental hash equal to a from-scratch hash.
func TestMakeUnmakeRestores(t *testing.T) {
	for _, tc := range perftCases {
		p, _ := ParseFEN(tc.fen)
		checkTree(t, p, 3)
	}
}

func checkTree(t *testing.T, p *Position, depth int) {
	if depth == 0 {
		return
	}
	var ml MoveList
	p.GenerateLegal(&ml)
	before, beforeFEN := *p, p.FEN()
	for _, m := range ml.Moves() {
		u := p.MakeMove(m)
		if p.hash != p.computeHash() {
			t.Fatalf("%s after %s: incremental hash mismatch", beforeFEN, m)
		}
		checkTree(t, p, depth-1)
		p.UnmakeMove(m, u)
		if *p != before {
			t.Fatalf("%s: unmake %s gave %s", beforeFEN, m, p.FEN())
		}
	}
}

func TestMoveUCI(t *testing.T) {
	p, _ := ParseFEN("rnbq1k1r/pp1Pbppp/2p5/8/2B5/8/PPP1NnPP/RNBQK2R w KQ - 1 8")
	for _, s := range []string{"d7c8q", "e1g1", "c4f7"} {
		m, ok := p.ParseUCI(s)
		if !ok || m.String() != s {
			t.Errorf("ParseUCI(%q) = %v,%v", s, m, ok)
		}
	}
	for _, s := range []string{"e1c1", "a1a8", "d7d8", "zz", ""} { // illegal or malformed
		if _, ok := p.ParseUCI(s); ok {
			t.Errorf("ParseUCI(%q) accepted", s)
		}
	}
}

func TestStatus(t *testing.T) {
	cases := []struct {
		fen                        string
		check, mate, stale, insuff bool
	}{
		{StartFEN, false, false, false, false},
		{"rnb1kbnr/pppp1ppp/8/4p3/6Pq/5P2/PPPPP2P/RNBQKBNR w KQkq - 1 3", true, true, false, false}, // fool's mate
		{"7k/5Q2/6K1/8/8/8/8/8 b - - 0 1", false, false, true, false},
		{"8/8/4k3/8/8/3NK3/8/8 w - - 0 1", false, false, false, true},   // K+N vs K
		{"8/8/4k3/8/8/3BK3/8/8 w - - 0 1", false, false, false, true},   // K+B vs K
		{"8/8/4k3/8/8/3RK3/8/8 w - - 0 1", false, false, false, false},  // rook mates
		{"8/8/4kb2/8/8/3BK3/8/8 w - - 0 1", false, false, false, false}, // opposite bishops: mate possible
	}
	for _, c := range cases {
		p, err := ParseFEN(c.fen)
		if err != nil {
			t.Fatal(err)
		}
		if p.InCheck() != c.check || p.IsCheckmate() != c.mate || p.IsStalemate() != c.stale || p.InsufficientMaterial() != c.insuff {
			t.Errorf("%s: check=%v mate=%v stale=%v insuff=%v", c.fen, p.InCheck(), p.IsCheckmate(), p.IsStalemate(), p.InsufficientMaterial())
		}
	}
}

func TestGenerateLegalNoAlloc(t *testing.T) {
	p, _ := ParseFEN(perftCases[1].fen)
	var ml MoveList
	if n := testing.AllocsPerRun(100, func() { p.GenerateLegal(&ml) }); n != 0 {
		t.Fatalf("GenerateLegal allocates %v per run", n)
	}
}

func BenchmarkPerft4Kiwipete(b *testing.B) {
	p, _ := ParseFEN(perftCases[1].fen)
	b.ReportAllocs()
	for b.Loop() {
		Perft(p, 4)
	}
}

func TestMoveStringNoAlloc(t *testing.T) {
	m := newMove(12, 28, Pawn, NoPiece)
	if n := testing.AllocsPerRun(100, func() { sink = m.String() }); n != 0 {
		t.Fatalf("Move.String allocates %v per call", n)
	}
	if m.String() != "e2e4" {
		t.Fatalf("got %q", m.String())
	}
}

func TestFENAllocsOnce(t *testing.T) {
	p, _ := ParseFEN(perftCases[1].fen)
	if n := testing.AllocsPerRun(100, func() { sink = p.FEN() }); n > 1 {
		t.Fatalf("FEN allocates %v times per call, want 1", n)
	}
}

var sink string

// GenerateCaptures must be exactly the legal captures and promotions.
func TestGenerateCapturesMatchesLegalFilter(t *testing.T) {
	var check func(p *Position, depth int)
	check = func(p *Position, depth int) {
		var all, caps MoveList
		p.GenerateLegal(&all)
		p.GenerateCaptures(&caps)
		want := map[Move]bool{}
		for _, m := range all.Moves() {
			if m.IsCapture() || m.Promo() != NoPiece {
				want[m] = true
			}
		}
		if caps.Len() != len(want) {
			t.Fatalf("%s: %d captures, want %d", p.FEN(), caps.Len(), len(want))
		}
		for _, m := range caps.Moves() {
			if !want[m] {
				t.Fatalf("%s: unexpected %s", p.FEN(), m)
			}
		}
		if depth > 1 {
			for _, m := range all.Moves() {
				u := p.MakeMove(m)
				check(p, depth-1)
				p.UnmakeMove(m, u)
			}
		}
	}
	for _, tc := range perftCases {
		p, _ := ParseFEN(tc.fen)
		check(p, 3)
	}
}

func TestGenerateCapturesNoAlloc(t *testing.T) {
	p, _ := ParseFEN(perftCases[1].fen)
	var ml MoveList
	if n := testing.AllocsPerRun(100, func() { p.GenerateCaptures(&ml) }); n != 0 {
		t.Fatalf("GenerateCaptures allocates %v per run", n)
	}
}

func TestNullMoveRestores(t *testing.T) {
	p, _ := ParseFEN("rnbqkbnr/ppp1pppp/8/3pP3/8/8/PPPP1PPP/RNBQKBNR w KQkq d6 0 3")
	before := *p
	u := p.MakeNullMove()
	if p.Side() != Black || p.ep != NoSquare || p.halfmove != 0 || p.hash != p.computeHash() {
		t.Fatalf("after null: side %d ep %d hash ok %v", p.Side(), p.ep, p.hash == p.computeHash())
	}
	p.UnmakeNullMove(u)
	if *p != before {
		t.Fatalf("unmake null gave %s", p.FEN())
	}
}
