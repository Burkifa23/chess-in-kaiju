package engine

import "testing"

func TestSAN(t *testing.T) {
	cases := []struct{ fen, uci, san string }{
		{StartFEN, "e2e4", "e4"},
		{StartFEN, "g1f3", "Nf3"},
		{perftCases[1].fen, "e1g1", "O-O"},
		{perftCases[1].fen, "e1c1", "O-O-O"},
		{perftCases[1].fen, "d5e6", "dxe6"},
		{perftCases[1].fen, "e5f7", "Nxf7"},
		{"4k3/8/8/8/8/8/8/N1N1K3 w - - 0 1", "a1b3", "Nab3"},    // file disambiguation
		{"4k3/8/8/N7/8/8/8/N3K3 w - - 0 1", "a1b3", "N1b3"},     // rank disambiguation
		{"7k/2N5/8/8/8/2N1N3/8/4K3 w - - 0 1", "c3d5", "Nc3d5"}, // both needed: c7 shares the file, e3 the rank
		{"8/4P3/8/8/8/8/k7/4K3 w - - 0 1", "e7e8q", "e8=Q"},     // promotion
		{"8/4P3/8/8/8/8/k7/4K3 w - - 0 1", "e7e8n", "e8=N"},     // underpromotion
		{"rnbqkbnr/pppp1ppp/8/4p3/2B1P3/8/PPPP1PPP/RNBQK1NR w KQkq - 0 3", "c4f7", "Bxf7+"},
		{"r1bqkb1r/pppp1ppp/2n2n2/4p2Q/2B1P3/8/PPPP1PPP/RNB1K1NR w KQkq - 4 4", "h5f7", "Qxf7#"},
		{"rnbqkbnr/ppp1p1pp/8/3pPp2/8/8/PPPP1PPP/RNBQKBNR w KQkq f6 0 3", "e5f6", "exf6"}, // en passant
	}
	for _, c := range cases {
		p, err := ParseFEN(c.fen)
		if err != nil {
			t.Fatalf("%s: %v", c.fen, err)
		}
		m, ok := p.ParseUCI(c.uci)
		if !ok {
			t.Fatalf("%s: %s not legal", c.fen, c.uci)
		}
		before := *p
		if got := p.SAN(m); got != c.san {
			t.Errorf("%s %s: got %q want %q", c.fen, c.uci, got, c.san)
		}
		if *p != before {
			t.Fatalf("SAN changed the position")
		}
	}
}
