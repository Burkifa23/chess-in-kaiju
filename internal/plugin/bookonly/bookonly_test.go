package bookonly

import (
	"os"
	"path/filepath"
	"testing"

	"chessinkaiju/internal/match"
	"chessinkaiju/internal/plugin"
)

func TestOnlyBookMovesWhileInBook(t *testing.T) {
	book := filepath.Join(t.TempDir(), "book.txt")
	os.WriteFile(book, []byte("# comment\ne2e4 e7e5 g1f3\n\nd2d4 d7d5\n"), 0o600)
	obs, err := plugin.Build("bookonly:" + book)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		moves []string
		next  string
		ok    bool
	}{
		{nil, "e2e4", true},
		{nil, "c2c4", false},
		{[]string{"e2e4"}, "e7e5", true},
		{[]string{"e2e4"}, "d7d5", false},
		{[]string{"d2d4", "d7d5"}, "c2c4", true}, // line finished: free play
		{[]string{"e2e4", "e7e5", "g1f3"}, "a7a6", true},
	}
	for _, c := range cases {
		err := obs.Validate(match.GameView{Moves: c.moves}, c.next)
		if (err == nil) != c.ok {
			t.Errorf("after %v, %s: err=%v want ok=%v", c.moves, c.next, err, c.ok)
		}
	}
}

func TestNeedsReadableBook(t *testing.T) {
	if _, err := plugin.Build("bookonly:/no/such/file"); err == nil {
		t.Fatal("missing book accepted")
	}
}
