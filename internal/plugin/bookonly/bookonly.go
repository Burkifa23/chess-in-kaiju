// Package bookonly is an example veto plugin: while a game is still inside
// an opening book, only book moves are allowed. Enable with
// -plugins=bookonly:<book file>; the file has one line of space-separated UCI
// moves per opening, # starts a comment.
package bookonly

import (
	"bufio"
	"errors"
	"os"
	"slices"
	"strings"

	"chessinkaiju/internal/match"
	"chessinkaiju/internal/plugin"
)

func init() {
	plugin.Register("bookonly", func(path string) (match.Observer, error) {
		if path == "" {
			return nil, errors.New("needs a book file: bookonly:<file>")
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		var b book
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line, _, _ := strings.Cut(sc.Text(), "#")
			if moves := strings.Fields(line); len(moves) > 0 {
				b.lines = append(b.lines, moves)
			}
		}
		if len(b.lines) == 0 {
			return nil, errors.New("book file has no lines")
		}
		return b, sc.Err()
	})
}

// book is read-only after construction, so concurrent rooms can share it.
type book struct {
	match.NopObserver
	lines [][]string
}

// Validate allows any move once no book line continues the game;
// otherwise the move must continue one of them.
func (b book) Validate(g match.GameView, uci string) error {
	inBook := false
	for _, line := range b.lines {
		if len(line) > len(g.Moves) && slices.Equal(line[:len(g.Moves)], g.Moves) {
			if line[len(g.Moves)] == uci {
				return nil
			}
			inBook = true
		}
	}
	if inBook {
		return errors.New("book only: " + uci + " is not in the opening book")
	}
	return nil
}
