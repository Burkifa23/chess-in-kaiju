package ai

import (
	"testing"

	"chessinkaiju/internal/engine"
)

func TestEmbeddedBookIsLegal(t *testing.T) {
	b, err := parseBook(bookText)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) < 50 {
		t.Fatalf("only %d book positions", len(b))
	}
}

func TestBookParseRejectsIllegalMove(t *testing.T) {
	if _, err := parseBook("1 e2e4 e2e4\n"); err == nil {
		t.Fatal("accepted an illegal line")
	}
}

func TestBookMoveFromStart(t *testing.T) {
	p := mustFEN(t, engine.StartFEN)
	m, ok := BookMove(p)
	if _, legal := p.ParseUCI(m.String()); !ok || !legal {
		t.Fatalf("book move %s ok=%v", m, ok)
	}
	if _, ok := BookMove(mustFEN(t, "4k3/8/8/3q4/8/8/3R4/4K3 w - - 0 1")); ok {
		t.Fatal("book move for a position outside the book")
	}
}

func TestBookPickIsWeighted(t *testing.T) {
	b, err := parseBook("3 e2e4\n1 d2d4\n2 e2e4 e7e5\n")
	if err != nil {
		t.Fatal(err)
	}
	start := b[mustFEN(t, engine.StartFEN).Hash()]
	for r, want := range []string{"e2e4", "e2e4", "e2e4", "e2e4", "e2e4", "d2d4"} { // e4 weight 3+2
		if got := pickWeighted(start, r).String(); got != want {
			t.Errorf("r=%d: got %s want %s", r, got, want)
		}
	}
}
