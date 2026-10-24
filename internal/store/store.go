// Package store makes active games survive a server crash: an append-only
// log (one JSON record per line) of game starts, moves and ends. On startup
// Open replays it and returns the games that never ended. The log is
// compacted down to just the unfinished games at startup and again whenever
// it grows past a size limit, so it stays small however long the server runs.
package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"chessinkaiju/internal/match"
)

const fileName = "games.wal"

// DefaultLimit is the log size that triggers a compaction while running.
const DefaultLimit = 64 << 20

// Game is everything needed to resume an unfinished game.
type Game struct {
	ID        string
	FEN       string // "" = standard start
	TC        match.TimeControl
	AI        [2]bool
	Seats     [2]string // session tokens, "" for AI seats
	Accounts  [2]int64  // player accounts, 0 = guest or AI
	Rated     bool
	AILevel   int // match.Config.AILevel
	Moves     []string
	Remaining [2]time.Duration // zero until the first move
}

// record is one log line. Start-only fields are slices so omitempty keeps
// move and end records short.
type record struct {
	K     string   `json:"k"` // start, move, end
	ID    string   `json:"id"`
	FEN   string   `json:"fen,omitempty"`
	TC    []int64  `json:"tc,omitempty"` // base, inc, delay in ms
	AI    []bool   `json:"ai,omitempty"`
	Seats []string `json:"seats,omitempty"`
	Acc   []int64  `json:"acc,omitempty"` // accounts, start records only
	Rated bool     `json:"rated,omitempty"`
	Lvl   int      `json:"lvl,omitempty"` // AI level, start records only
	UCI   string   `json:"uci,omitempty"`
	W     int64    `json:"w,omitempty"` // clocks after the move, ms
	B     int64    `json:"b,omitempty"`
}

// Log is a match.Observer that records every game it sees. Appends block if
// the writer falls behind: losing a record is worse than a slower move.
type Log struct {
	match.NopObserver
	path   string
	limit  int64
	f      *os.File // owned by the writer goroutine
	ch     chan record
	done   chan error
	mu     sync.RWMutex // guards closed against appends racing Close
	closed bool
}

// Open is OpenWithLimit with DefaultLimit.
func Open(dir string) (*Log, []Game, error) { return OpenWithLimit(dir, DefaultLimit) }

// OpenWithLimit replays dir/games.wal (creating dir if needed), compacts it
// to the active games, and starts the writer, which compacts again whenever
// the file passes limit bytes.
func OpenWithLimit(dir string, limit int64) (*Log, []Game, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	path := filepath.Join(dir, fileName)
	live, err := replay(path)
	if err != nil {
		return nil, nil, err
	}
	games := live.list()
	size, err := compact(path, games)
	if err != nil {
		return nil, nil, err
	}
	// Tokens in the log are bearer secrets. 0600 is owner-only on POSIX;
	// on Windows the file inherits the folder's permissions.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, err
	}
	l := &Log{path: path, limit: limit, f: f, ch: make(chan record, 4096), done: make(chan error, 1)}
	go l.write(live, size)
	return l, games, nil
}

// liveGames is the set of unfinished games, in start order.
type liveGames struct {
	order []string
	byID  map[string]*Game
}

func newLive() *liveGames { return &liveGames{byID: map[string]*Game{}} }

func (lg *liveGames) apply(r record) error {
	switch r.K {
	case "start":
		if len(r.TC) != 3 || len(r.AI) != 2 || len(r.Seats) != 2 {
			return errors.New("start record missing fields")
		}
		if lg.byID[r.ID] == nil {
			lg.order = append(lg.order, r.ID)
		}
		g := &Game{
			ID: r.ID, FEN: r.FEN, AI: [2]bool(r.AI), Seats: [2]string(r.Seats), Rated: r.Rated, AILevel: r.Lvl,
			TC: match.TimeControl{Base: ms(r.TC[0]), Inc: ms(r.TC[1]), Delay: ms(r.TC[2])},
		}
		if len(r.Acc) == 2 { // logs written before accounts existed have none
			g.Accounts = [2]int64(r.Acc)
		}
		lg.byID[r.ID] = g
	case "move":
		if g := lg.byID[r.ID]; g != nil {
			g.Moves = append(g.Moves, r.UCI)
			g.Remaining = [2]time.Duration{ms(r.W), ms(r.B)}
		}
	case "end":
		delete(lg.byID, r.ID)
	default:
		return fmt.Errorf("unknown record kind %q", r.K)
	}
	return nil
}

func (lg *liveGames) list() []Game {
	var games []Game
	order := lg.order[:0]
	seen := map[string]bool{} // an id that ended and started again appears twice in order
	for _, id := range lg.order {
		if g := lg.byID[id]; g != nil && !seen[id] {
			seen[id] = true
			games = append(games, *g)
			order = append(order, id)
		}
	}
	lg.order = order // drop ended games so order does not grow forever
	return games
}

// replay streams the log line by line. A torn final line (a crash mid-write)
// is ignored; a bad line anywhere else means the file is corrupt.
func replay(path string) (*liveGames, error) {
	live := newLive()
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return live, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	for n := 1; ; n++ {
		line, err := r.ReadBytes('\n')
		last := errors.Is(err, io.EOF)
		if err != nil && !last {
			return nil, err
		}
		if len(line) > 0 {
			var rec record
			perr := json.Unmarshal(line, &rec)
			if perr == nil {
				perr = live.apply(rec)
			}
			if perr != nil && !last {
				return nil, fmt.Errorf("store: %s line %d: %w", path, n, perr)
			}
		}
		if last {
			return live, nil
		}
	}
}

// compact rewrites the log with only the given games: write a temp file,
// fsync it, then rename over the old log. The rename is the atomic step, so a
// crash at any point leaves either the old log or the new one, never a mix.
// It returns the new file's size.
func compact(path string, games []Game) (int64, error) {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	cw := &countingWriter{w: f}
	w := bufio.NewWriter(cw)
	enc := json.NewEncoder(w)
	for _, g := range games {
		r := startRecord(g.ID, g.FEN, g.TC, g.AI, g.Seats, g.Accounts, g.Rated)
		r.Lvl = g.AILevel
		enc.Encode(r)
		for i, uci := range g.Moves {
			r := record{K: "move", ID: g.ID, UCI: uci}
			if i == len(g.Moves)-1 { // only the latest clocks matter
				r.W, r.B = g.Remaining[0].Milliseconds(), g.Remaining[1].Milliseconds()
			}
			enc.Encode(r)
		}
	}
	if err := errors.Join(w.Flush(), f.Sync(), f.Close()); err != nil {
		return 0, err
	}
	return cw.n, os.Rename(tmp, path)
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func startRecord(id, fen string, tc match.TimeControl, ai [2]bool, seats [2]string, acc [2]int64, rated bool) record {
	r := record{K: "start", ID: id, FEN: fen, AI: ai[:], Seats: seats[:], Rated: rated,
		TC: []int64{tc.Base.Milliseconds(), tc.Inc.Milliseconds(), tc.Delay.Milliseconds()}}
	if acc != [2]int64{} {
		r.Acc = acc[:]
	}
	return r
}

func ms(n int64) time.Duration { return time.Duration(n) * time.Millisecond }

// write is the single writer goroutine: group commit. It writes whatever is
// queued, fsyncs once, and repeats; records arriving during an fsync go out
// together in the next batch. It mirrors the unfinished games in memory so it
// can compact the file when it passes the limit.
func (l *Log) write(live *liveGames, size int64) {
	cw := &countingWriter{w: l.f, n: size}
	w := bufio.NewWriter(cw)
	enc := json.NewEncoder(w)
	var firstErr error
	fail := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
			slog.Error("crash log write failed; games after this point may not survive a crash", "file", l.path, "err", err)
		}
	}
	put := func(r record) {
		fail(enc.Encode(r))
		live.apply(r)
	}
	threshold := l.limit
	for r := range l.ch {
		put(r)
	drain:
		for {
			select {
			case r, ok := <-l.ch:
				if !ok {
					break drain
				}
				put(r)
			default:
				break drain
			}
		}
		fail(errors.Join(w.Flush(), l.f.Sync()))
		if cw.n > threshold && firstErr == nil {
			// Swap in a file holding only the unfinished games. If the live
			// set itself is large, wait for it to double before trying again.
			fail(l.f.Close())
			size, err := compact(l.path, live.list())
			fail(err)
			f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			fail(err)
			if err == nil {
				l.f, cw.w, cw.n = f, f, size
				w.Reset(cw)
				threshold = max(l.limit, 2*size)
			}
		}
	}
	err := errors.Join(firstErr, w.Flush(), l.f.Sync(), l.f.Close())
	l.done <- err
}

func (l *Log) append(r record) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if !l.closed {
		l.ch <- r
	}
}

func (l *Log) Started(g match.GameView) {
	c := g.Config
	r := startRecord(g.ID, c.FEN, c.TC, c.AI, c.Seats, c.Accounts, c.Rated)
	r.Lvl = c.AILevel
	l.append(r)
}

func (l *Log) Moved(g match.GameView) {
	l.append(record{K: "move", ID: g.ID, UCI: g.Moves[len(g.Moves)-1], W: g.State.WhiteMs, B: g.State.BlackMs})
}

func (l *Log) Ended(g match.GameView) { l.append(record{K: "end", ID: g.ID}) }

// Close flushes and fsyncs everything appended so far and reports the first
// write error, if any. Later appends are dropped.
func (l *Log) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	close(l.ch)
	l.mu.Unlock()
	return <-l.done
}
