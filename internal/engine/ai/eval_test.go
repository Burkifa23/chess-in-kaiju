package ai

import (
	"strings"
	"testing"

	"chessinkaiju/internal/engine"
)

// Each term is checked on a pair of positions that differ only in that feature.
func TestEvalTerms(t *testing.T) {
	w := engine.White
	pawns := func(fen string) (int, int) { return pawnStructure(mustFEN(t, fen), w) }
	act := func(fen string, c engine.Color) (int, int, int) { return activity(mustFEN(t, fen), c) }
	less := func(name string, a, b int) {
		t.Helper()
		if a >= b {
			t.Errorf("%s: %d should be < %d", name, a, b)
		}
	}

	dmg, deg := pawns("4k3/3ppp2/8/8/8/4P3/3PP3/4K3 w - - 0 1") // e2+e3 doubled
	mg, eg := pawns("4k3/3ppp2/8/8/8/5P2/3PP3/4K3 w - - 0 1")
	less("doubled mg", dmg, mg)
	less("doubled eg", deg, eg)

	imh, ieg := pawns("4k3/pppp4/8/8/8/8/P1P5/4K3 w - - 0 1") // a2, c2 isolated
	mg, eg = pawns("4k3/pppp4/8/8/8/8/1PP5/4K3 w - - 0 1")
	less("isolated mg", imh, mg)
	less("isolated eg", ieg, eg)

	bmg, beg := pawns("4k3/3p4/8/4P3/8/8/8/4K3 w - - 0 1") // d7 guards e6
	pmg, peg := pawns("4k3/p7/8/4P3/8/8/8/4K3 w - - 0 1")
	fmg, feg := pawns("4k3/p7/4P3/8/8/8/8/4K3 w - - 0 1")
	less("passed mg", bmg, pmg)
	less("passed eg", beg, peg)
	less("passed rank mg", pmg, fmg)
	less("passed rank eg", peg, feg)

	cornerMg, cornerEg, _ := act("4k3/8/8/8/8/8/8/N3K3 w - - 0 1", w)
	centreMg, centreEg, _ := act("4k3/8/8/8/3N4/8/8/4K3 w - - 0 1", w)
	less("knight mobility mg", cornerMg, centreMg)
	less("knight mobility eg", cornerEg, centreEg)
	shutMg, _, _ := act("4k3/8/8/8/8/1P1P4/2B5/4K3 w - - 0 1", w) // own pawns block the bishop
	openMg, _, _ := act("4k3/8/8/8/8/8/2B5/4K3 w - - 0 1", w)
	less("bishop mobility", shutMg, openMg)

	less("pawn shield",
		kingShield(mustFEN(t, "4k3/8/8/8/5PPP/8/8/6K1 w - - 0 1"), w),
		kingShield(mustFEN(t, "4k3/8/8/8/8/8/5PPP/6K1 w - - 0 1"), w))
	_, _, far := act("qn4k1/8/8/8/8/8/5PPP/6K1 w - - 0 1", engine.Black)
	_, _, near := act("6k1/8/8/8/6nq/8/5PPP/6K1 w - - 0 1", engine.Black)
	less("king attackers", far, near)
	less("king danger", kingDanger(far), kingDanger(near))

	nmg, neg := bishopPair(mustFEN(t, "4k3/8/8/8/8/8/8/2B1KN2 w - - 0 1"), w)
	bmg, beg = bishopPair(mustFEN(t, "4k3/8/8/8/8/8/8/2B1KB2 w - - 0 1"), w)
	less("bishop pair mg", nmg, bmg)
	less("bishop pair eg", neg, beg)
}

// Tapering: in a pawn ending the king belongs in the centre, not the corner
// a middlegame table prefers.
func TestEvalTaperedKing(t *testing.T) {
	corner := Evaluate(mustFEN(t, "4k3/8/8/8/8/8/4P3/7K w - - 0 1"))
	centre := Evaluate(mustFEN(t, "4k3/8/8/8/4K3/8/4P3/8 w - - 0 1"))
	if corner >= centre {
		t.Fatalf("corner king %d >= centre king %d", corner, centre)
	}
	mgCorner := Evaluate(mustFEN(t, "rnbq1rk1/pppppppp/8/8/8/8/PPPPPPPP/RNBQ1RK1 w - - 0 1"))
	mgCentre := Evaluate(mustFEN(t, "rnbq1rk1/pppppppp/8/8/4K3/8/PPPPPPPP/RNBQ1R2 w - - 0 1"))
	if mgCentre >= mgCorner {
		t.Fatalf("middlegame: centre king %d >= castled king %d", mgCentre, mgCorner)
	}
}

// mirror flips the board top to bottom and swaps the colours.
func mirror(fen string) string {
	f := strings.Fields(fen)
	ranks := strings.Split(f[0], "/")
	for i, j := 0, len(ranks)-1; i < j; i, j = i+1, j-1 {
		ranks[i], ranks[j] = ranks[j], ranks[i]
	}
	swap := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' {
				return r - 32
			} else if r >= 'A' && r <= 'Z' {
				return r + 32
			}
			return r
		}, s)
	}
	f[0] = swap(strings.Join(ranks, "/"))
	f[1] = map[string]string{"w": "b", "b": "w"}[f[1]]
	if f[2] != "-" {
		f[2] = swap(f[2])
	}
	if f[3] != "-" {
		f[3] = f[3][:1] + string('9'-rune(f[3][1])+'0')
	}
	return strings.Join(f, " ")
}

func TestEvalColourSymmetric(t *testing.T) {
	for _, fen := range []string{
		engine.StartFEN,
		"r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1",
		"8/2p5/3p4/KP5r/1R3p1k/8/4P1P1/8 w - - 0 1",
		"r3k2r/Pppp1ppp/1b3nbN/nP6/BBP1P3/q4N2/Pp1P2PP/R2Q1RK1 w kq - 0 1",
		"rnbq1k1r/pp1Pbppp/2p5/8/2B5/8/PPP1NnPP/RNBQK2R w KQ - 1 8",
		"6k1/8/8/8/6nq/8/5PPP/6K1 w - - 0 1",
	} {
		if a, b := Evaluate(mustFEN(t, fen)), Evaluate(mustFEN(t, mirror(fen))); a != b {
			t.Errorf("%s: %d, mirrored %d", fen, a, b)
		}
	}
}

func TestEvaluateNoAlloc(t *testing.T) {
	p := mustFEN(t, "r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1")
	if n := testing.AllocsPerRun(100, func() { Evaluate(p) }); n != 0 {
		t.Fatalf("Evaluate allocates %v", n)
	}
}

func BenchmarkEvaluate(b *testing.B) {
	p := mustFEN(b, "r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1")
	for b.Loop() {
		Evaluate(p)
	}
}
