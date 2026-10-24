package store

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"chessinkaiju/internal/match"
)

var tc = match.TimeControl{Base: 5 * time.Minute, Inc: 3 * time.Second, Delay: time.Second}

func view(id string, moves []string, w, b int64) match.GameView {
	return match.GameView{
		ID:     id,
		Config: match.Config{ID: id, TC: tc, AI: [2]bool{false, true}, Seats: [2]string{"tokW", ""}},
		Moves:  moves,
		State:  match.State{WhiteMs: w, BlackMs: b, Status: "playing"},
	}
}

func open(t *testing.T, dir string) (*Log, []Game) {
	t.Helper()
	l, games, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return l, games
}

func TestReopenRestoresActiveGamesOnly(t *testing.T) {
	dir := t.TempDir()
	l, games := open(t, dir)
	if len(games) != 0 {
		t.Fatalf("fresh dir has %d games", len(games))
	}
	l.Started(view("g1", nil, 300000, 300000))
	l.Moved(view("g1", []string{"e2e4"}, 299000, 300000))
	l.Moved(view("g1", []string{"e2e4", "e7e5"}, 299000, 298500))
	l.Started(view("g2", nil, 300000, 300000))
	l.Moved(view("g2", []string{"d2d4"}, 300000, 300000))
	l.Ended(view("g2", []string{"d2d4"}, 300000, 300000))
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	l2, games := open(t, dir)
	defer l2.Close()
	want := []Game{{
		ID: "g1", FEN: "", TC: tc, AI: [2]bool{false, true}, Seats: [2]string{"tokW", ""},
		Moves: []string{"e2e4", "e7e5"}, Remaining: [2]time.Duration{299 * time.Second, 298500 * time.Millisecond},
	}}
	if !reflect.DeepEqual(games, want) {
		t.Fatalf("got  %+v\nwant %+v", games, want)
	}
}

func TestCompactionDropsFinishedGames(t *testing.T) {
	dir := t.TempDir()
	l, _ := open(t, dir)
	l.Started(view("done", nil, 1, 1))
	l.Ended(view("done", nil, 1, 1))
	l.Started(view("live", nil, 1, 1))
	l.Close()
	l2, _ := open(t, dir)
	l2.Close()
	b, _ := os.ReadFile(filepath.Join(dir, "games.wal"))
	if strings.Contains(string(b), `"done"`) || !strings.Contains(string(b), `"live"`) {
		t.Fatalf("log after compaction:\n%s", b)
	}
}

func TestTornLastLineIsIgnored(t *testing.T) {
	dir := t.TempDir()
	l, _ := open(t, dir)
	l.Started(view("g1", nil, 1, 1))
	l.Moved(view("g1", []string{"e2e4"}, 1, 1))
	l.Close()
	f, _ := os.OpenFile(filepath.Join(dir, "games.wal"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"k":"move","id":"g1","uc`) // crash mid-write
	f.Close()
	l2, games := open(t, dir)
	defer l2.Close()
	if len(games) != 1 || len(games[0].Moves) != 1 {
		t.Fatalf("%+v", games)
	}
}

func TestCorruptMiddleLineIsAnError(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "games.wal"), []byte("garbage\n{\"k\":\"end\",\"id\":\"x\"}\n"), 0o600)
	if _, _, err := Open(dir); err == nil {
		t.Fatal("corrupt log accepted")
	}
}

func TestAppendAfterCloseIsDropped(t *testing.T) {
	l, _ := open(t, t.TempDir())
	l.Close()
	l.Moved(view("g1", []string{"e2e4"}, 1, 1)) // a room finishing during shutdown must not panic
}

func TestManyConcurrentWritersAllDurable(t *testing.T) {
	dir := t.TempDir()
	l, _ := open(t, dir)
	done := make(chan struct{})
	for i := range 50 {
		go func() {
			id := string(rune('a'+i%26)) + string(rune('A'+i/26))
			l.Started(view(id, nil, 1, 1))
			for n := 1; n <= 20; n++ {
				l.Moved(view(id, make([]string, n), 1, 1))
			}
			done <- struct{}{}
		}()
	}
	for range 50 {
		<-done
	}
	l.Close()
	l2, games := open(t, dir)
	defer l2.Close()
	if len(games) != 50 {
		t.Fatalf("%d games", len(games))
	}
	for _, g := range games {
		if len(g.Moves) != 20 {
			t.Fatalf("%s has %d moves", g.ID, len(g.Moves))
		}
	}
}

// Review finding: the log grew without bound while running. It now compacts
// itself once it passes a size limit, keeping only unfinished games.
func TestLogCompactsWhileRunning(t *testing.T) {
	dir := t.TempDir()
	l, _, err := OpenWithLimit(dir, 4096)
	if err != nil {
		t.Fatal(err)
	}
	moves := []string{}
	for g := range 40 { // 40 finished games: far more than 4 KB of records
		id := fmt.Sprintf("done%02d", g)
		l.Started(view(id, nil, 1, 1))
		for range 10 {
			moves = append(moves, "e2e4")
			l.Moved(view(id, moves, 1, 1))
		}
		l.Ended(view(id, moves, 1, 1))
	}
	l.Started(view("live", nil, 1, 1))
	l.Moved(view("live", []string{"d2d4"}, 7, 8))
	l.Close()
	fi, _ := os.Stat(filepath.Join(dir, "games.wal"))
	if fi.Size() > 8192 {
		t.Fatalf("log is %d bytes: not compacted while running", fi.Size())
	}
	l2, games := open(t, dir)
	defer l2.Close()
	if len(games) != 1 || games[0].ID != "live" || games[0].Moves[0] != "d2d4" || games[0].Remaining[1] != 8*time.Millisecond {
		t.Fatalf("%+v", games)
	}
}

// Move records carry only what a move needs.
func TestMoveRecordsAreSmall(t *testing.T) {
	dir := t.TempDir()
	l, _ := open(t, dir)
	l.Started(view("g", nil, 1, 1))
	l.Moved(view("g", []string{"e2e4"}, 1, 1))
	l.Close()
	b, _ := os.ReadFile(filepath.Join(dir, "games.wal"))
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if strings.Contains(lines[1], "seats") || strings.Contains(lines[1], `"tc"`) {
		t.Fatalf("move record carries start fields: %s", lines[1])
	}
}

// Review finding: write errors were silent until Close.
func TestWriteErrorIsLogged(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	l, _ := open(t, t.TempDir())
	l.f.Close() // simulate the disk going away under the writer
	l.Started(view("g", nil, 1, 1))
	l.Close()
	if !strings.Contains(buf.String(), "crash log write failed") {
		t.Fatalf("no error logged: %q", buf.String())
	}
}

// A rated game must stay rated (and keep its accounts) across a crash.
func TestRatedGameKeepsAccountsAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	l, _ := open(t, dir)
	g := view("r1", nil, 1, 1)
	g.Config.Accounts, g.Config.Rated = [2]int64{7, 9}, true
	l.Started(g)
	l.Close()
	l2, games := open(t, dir)
	defer l2.Close()
	if len(games) != 1 || games[0].Accounts != [2]int64{7, 9} || !games[0].Rated {
		t.Fatalf("%+v", games)
	}
}

func TestAILevelSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	l, _ := open(t, dir)
	g := view("lv", nil, 1, 1)
	g.Config.AILevel = 2
	l.Started(g)
	l.Close()
	// The first reopen reads the original log and compacts it; the second reads the compacted file.
	for range 2 {
		l2, games := open(t, dir)
		l2.Close()
		if len(games) != 1 || games[0].AILevel != 2 {
			t.Fatalf("%+v", games)
		}
	}
}
