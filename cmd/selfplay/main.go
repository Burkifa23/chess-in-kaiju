// Command selfplay measures the current engine against the milestone-2
// engine (vendored in internal/oldengine): a match from book openings with
// colours swapped, and a tactics suite (a subset of Win At Chess).
//
//	go run ./cmd/selfplay -games 60 -movetime 100ms
package main

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	oldengine "chessinkaiju/cmd/selfplay/internal/oldengine"
	oldai "chessinkaiju/cmd/selfplay/internal/oldengine/ai"
	"chessinkaiju/internal/engine"
	"chessinkaiju/internal/engine/ai"
)

var (
	//go:embed tactics.epd
	tacticsEPD string
	//go:embed openings.txt
	openingsText string
)

const maxPlies = 400 // adjudicate a draw after this many plies

func main() {
	games := flag.Int("games", 60, "games to play (openings are cycled, colours alternate)")
	movetime := flag.Duration("movetime", 100*time.Millisecond, "time per move for both engines")
	par := flag.Int("parallel", max(1, runtime.GOMAXPROCS(0)/2), "games played at once")
	tactics := flag.Duration("tactics", 10*time.Millisecond, "time per tactics position, one at a time (0 skips the suite)")
	flag.Parse()

	if *tactics > 0 {
		ts, err := parseEPD(tacticsEPD)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		n, o := solveCount(ts, newEngine, *tactics, 1), solveCount(ts, oldEngine, *tactics, 1)
		fmt.Printf("tactics (%d positions, %v each): new %d (%.0f%%), old %d (%.0f%%)\n",
			len(ts), *tactics, n, pct(n, len(ts)), o, pct(o, len(ts)))
	}

	w, d, l := match(parseOpenings(openingsText), *games, *movetime, *par)
	score := (float64(w) + float64(d)/2) / float64(w+d+l)
	fmt.Printf("match (%d games, %v/move): new +%d =%d -%d, score %.1f%%, Elo %+.0f\n",
		w+d+l, *movetime, w, d, l, 100*score, elo(score))
	if score <= 0.6 {
		os.Exit(1)
	}
}

func pct(a, b int) float64 { return 100 * float64(a) / float64(b) }

// elo converts a match score to a rating difference (logistic model).
func elo(score float64) float64 {
	score = min(max(score, 0.001), 0.999)
	return -400 * math.Log10(1/score-1)
}

func parseOpenings(text string) [][]string {
	var ops [][]string
	for _, line := range strings.Split(text, "\n") {
		if f := strings.Fields(line); len(f) > 0 && !strings.HasPrefix(f[0], "#") {
			ops = append(ops, f)
		}
	}
	return ops
}

// game keeps one game in both engines' position types.
type game struct {
	cur           *engine.Position
	old           *oldengine.Position
	hist, oldHist []uint64 // hashes before each move, oldest first
}

func newGame(moves []string) (*game, error) {
	cur, _ := engine.ParseFEN(engine.StartFEN)
	old, _ := oldengine.ParseFEN(oldengine.StartFEN)
	g := &game{cur: cur, old: old}
	for _, m := range moves {
		if err := g.play(m); err != nil {
			return nil, err
		}
	}
	return g, nil
}

func (g *game) play(uci string) error {
	m, ok := g.cur.ParseUCI(uci)
	om, ok2 := g.old.ParseUCI(uci)
	if !ok || !ok2 {
		return fmt.Errorf("illegal move %s in %s", uci, g.cur.FEN())
	}
	g.hist = append(g.hist, g.cur.Hash())
	g.oldHist = append(g.oldHist, g.old.Hash())
	g.cur.MakeMove(m)
	g.old.MakeMove(om)
	return nil
}

// result is White's score (1, 0.5, 0), or -1 while the game goes on.
func (g *game) result() float64 {
	p := g.cur
	switch {
	case p.IsCheckmate() && p.Side() == engine.White:
		return 0
	case p.IsCheckmate():
		return 1
	case p.IsStalemate(), p.InsufficientMaterial(), p.Halfmove() >= 100, len(g.hist) >= maxPlies:
		return 0.5
	}
	reps := 0
	for _, h := range g.hist {
		if h == p.Hash() {
			reps++
		}
	}
	if reps >= 2 {
		return 0.5
	}
	return -1
}

// playGame returns the new engine's score from one game.
func playGame(opening []string, newIsWhite bool, movetime time.Duration) float64 {
	g, err := newGame(opening)
	if err != nil {
		panic(err)
	}
	sNew, sOld := ai.NewSearcher(), oldai.NewSearcher()
	for {
		if r := g.result(); r >= 0 {
			if newIsWhite {
				return r
			}
			return 1 - r
		}
		ctx, cancel := context.WithTimeout(context.Background(), movetime)
		var mv string
		if (g.cur.Side() == engine.White) == newIsWhite {
			mv = sNew.Search(ctx, g.cur, 64, g.hist).String()
		} else {
			mv = sOld.Search(ctx, g.old, 64, g.oldHist).String()
		}
		cancel()
		if err := g.play(mv); err != nil {
			panic(err)
		}
	}
}

// match plays games from the openings in turn, each opening once per colour.
func match(openings [][]string, games int, movetime time.Duration, par int) (w, d, l int) {
	var mu sync.Mutex
	parallel(games, par, func(i int) {
		s := playGame(openings[i/2%len(openings)], i%2 == 0, movetime)
		mu.Lock()
		defer mu.Unlock()
		switch s {
		case 1:
			w++
		case 0.5:
			d++
		default:
			l++
		}
	})
	return w, d, l
}

func parallel(n, par int, fn func(i int)) {
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range par {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				fn(i)
			}
		}()
	}
	for i := range n {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
}

type tactic struct {
	fen  string
	best []string // SAN without check marks
}

// parseEPD reads lines of "<4 FEN fields> bm <SAN>...; id ...;" and checks
// every best move is legal.
func parseEPD(text string) ([]tactic, error) {
	var ts []tactic
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		i := slices.Index(f, "bm")
		if i != 4 {
			return nil, fmt.Errorf("no bm after the position: %q", line)
		}
		t := tactic{fen: strings.Join(f[:4], " ") + " 0 1"}
		p, err := engine.ParseFEN(t.fen)
		if err != nil {
			return nil, err
		}
		for _, s := range f[5:] {
			done := strings.HasSuffix(s, ";")
			s = strings.Trim(s, "+#;")
			if !legalSAN(p, s) {
				return nil, fmt.Errorf("%s: bm %s is not legal", t.fen, s)
			}
			t.best = append(t.best, s)
			if done {
				break
			}
		}
		ts = append(ts, t)
	}
	return ts, nil
}

func legalSAN(p *engine.Position, san string) bool {
	var ml engine.MoveList
	p.GenerateLegal(&ml)
	for _, m := range ml.Moves() {
		if strings.Trim(p.SAN(m), "+#") == san {
			return true
		}
	}
	return false
}

func solved(t tactic, uci string) bool {
	p, _ := engine.ParseFEN(t.fen)
	m, ok := p.ParseUCI(uci)
	return ok && slices.Contains(t.best, strings.Trim(p.SAN(m), "+#"))
}

// An engine answers a FEN with a UCI move within the time.
type engineFn func(fen string, movetime time.Duration) string

func newEngine(fen string, movetime time.Duration) string {
	p, _ := engine.ParseFEN(fen)
	s := ai.NewSearcher() // before the clock starts: zeroing the TT is not thinking
	ctx, cancel := context.WithTimeout(context.Background(), movetime)
	defer cancel()
	return s.Search(ctx, p, 64, nil).String()
}

func oldEngine(fen string, movetime time.Duration) string {
	p, _ := oldengine.ParseFEN(fen)
	s := oldai.NewSearcher()
	ctx, cancel := context.WithTimeout(context.Background(), movetime)
	defer cancel()
	return s.Search(ctx, p, 64, nil).String()
}

func solveCount(ts []tactic, e engineFn, movetime time.Duration, par int) int {
	var mu sync.Mutex
	n := 0
	parallel(len(ts), par, func(i int) {
		if solved(ts[i], e(ts[i].fen, movetime)) {
			mu.Lock()
			n++
			mu.Unlock()
		}
	})
	return n
}
