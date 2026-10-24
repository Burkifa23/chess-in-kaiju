package ai

import (
	_ "embed"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"

	"chessinkaiju/internal/engine"
)

//go:embed book.txt
var bookText string

type bookMove struct {
	move   engine.Move
	weight int
}

// ponytail: a curated text book of ~30 main lines; a Polyglot .bin is the upgrade for breadth.
var book = sync.OnceValue(func() map[uint64][]bookMove {
	b, err := parseBook(bookText)
	if err != nil {
		panic(err) // the embedded book is checked by TestEmbeddedBookIsLegal
	}
	return b
})

// parseBook plays every line from the start position, keyed by position hash,
// so transpositions between lines share their moves.
func parseBook(text string) (map[uint64][]bookMove, error) {
	b := map[uint64][]bookMove{}
	for n, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}
		w, err := strconv.Atoi(f[0])
		if err != nil || w <= 0 {
			return nil, fmt.Errorf("book line %d: bad weight %q", n+1, f[0])
		}
		p, _ := engine.ParseFEN(engine.StartFEN)
		for _, s := range f[1:] {
			m, ok := p.ParseUCI(s)
			if !ok {
				return nil, fmt.Errorf("book line %d: illegal move %s", n+1, s)
			}
			entries, found := b[p.Hash()], false
			for i := range entries {
				if entries[i].move == m {
					entries[i].weight += w
					found = true
				}
			}
			if !found {
				entries = append(entries, bookMove{m, w})
			}
			b[p.Hash()] = entries
			p.MakeMove(m)
		}
	}
	return b, nil
}

// pickWeighted returns the entry that r (0 <= r < total weight) falls on.
func pickWeighted(entries []bookMove, r int) engine.Move {
	for _, e := range entries {
		if r < e.weight {
			return e.move
		}
		r -= e.weight
	}
	return 0
}

// BookMove picks a book move for p at random, weighted, if p is in the book.
func BookMove(p *engine.Position) (engine.Move, bool) {
	entries := book()[p.Hash()]
	total := 0
	for _, e := range entries {
		total += e.weight
	}
	if total == 0 {
		return 0, false
	}
	return pickWeighted(entries, rand.IntN(total)), true
}
