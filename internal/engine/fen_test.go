package engine

import "testing"

const startFEN = "rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"

func TestFENRoundTrip(t *testing.T) {
	for _, fen := range []string{
		startFEN,
		"r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1",
		"rnbqkbnr/pppp1ppp/8/4p3/4P3/8/PPPP1PPP/RNBQKBNR w KQkq e6 0 2",
		"8/2p5/3p4/KP5r/1R3p1k/8/4P1P1/8 b - - 13 40",
	} {
		p, err := ParseFEN(fen)
		if err != nil {
			t.Fatalf("ParseFEN(%q): %v", fen, err)
		}
		if got := p.FEN(); got != fen {
			t.Errorf("round trip:\n got %q\nwant %q", got, fen)
		}
	}
}

func TestFENStartPieces(t *testing.T) {
	p, _ := ParseFEN(startFEN)
	if p.pieces[White][King] != 1<<4 { // e1
		t.Errorf("white king bitboard = %x", p.pieces[White][King])
	}
	if p.pieces[Black][Pawn] != 0xFF<<48 {
		t.Errorf("black pawns = %x", p.pieces[Black][Pawn])
	}
	if p.side != White || p.castle != 0xF || p.ep != NoSquare {
		t.Errorf("side=%d castle=%x ep=%d", p.side, p.castle, p.ep)
	}
}

func TestFENRejectsGarbage(t *testing.T) {
	for _, bad := range []string{
		"",
		"rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP w KQkq - 0 1",          // 7 ranks
		"rnbqkbnr/pppppppp/9/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1", // 9 files
		"rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR x KQkq - 0 1", // side
		"rnbqkbnr/ppppxppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1", // piece
		"8/8/8/8/8/8/8/8 w - - 0 1",                                // no kings
		"7k/8/8/8/8/8/8/K6Q w - - 0 1",                             // side not to move is in check
		"4k3/8/8/8/8/8/8/4K3 w K - 0 1",                            // castling right without rook
		"4k3/8/8/8/8/8/8/R3K2R w k - 0 1",                          // castling right without black rook
		"4k3/8/8/8/8/8/8/4K3 w - e6 0 1",                           // ep square with no pawn that just moved
		"4k3/8/8/4p3/8/8/8/4K3 b - e6 0 1",                         // ep rank wrong for side to move
	} {
		if _, err := ParseFEN(bad); err == nil {
			t.Errorf("ParseFEN(%q) accepted", bad)
		}
	}
}

func FuzzFEN(f *testing.F) {
	f.Add(startFEN)
	f.Add("8/2p5/3p4/KP5r/1R3p1k/8/4P1P1/8 b - - 13 40")
	f.Fuzz(func(t *testing.T, s string) {
		p, err := ParseFEN(s)
		if err != nil {
			return
		}
		q, err := ParseFEN(p.FEN())
		if err != nil {
			t.Fatalf("reparse of %q: %v", p.FEN(), err)
		}
		if q.FEN() != p.FEN() {
			t.Fatalf("unstable: %q vs %q", q.FEN(), p.FEN())
		}
		before := *p
		Perft(p, 2) // any accepted position must be safe to search
		if *p != before {
			t.Fatalf("perft did not restore %q", s)
		}
	})
}
