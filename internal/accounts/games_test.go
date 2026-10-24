package accounts

import (
	"strings"
	"testing"
	"time"

	"chessinkaiju/internal/match"
)

func register(t *testing.T, s *Store, name string) Player {
	t.Helper()
	p, err := s.Register(name, "password1")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func finished(id string, a, b int64, rated bool, result string) match.GameView {
	return match.GameView{
		ID:     id,
		Config: match.Config{TC: match.TimeControl{Base: 5 * time.Minute, Inc: 3 * time.Second}, Accounts: [2]int64{a, b}, Rated: rated},
		Moves:  []string{"e2e4", "e7e5", "f1c4", "b8c6", "d1h5", "g8f6", "h5f7"},
		State:  match.State{Status: "checkmate", Result: result},
	}
}

func TestRatedGameUpdatesBothPlayers(t *testing.T) {
	s := open(t)
	a, b := register(t, s, "alice"), register(t, s, "bob")
	var got [2]Player
	rec := s.Recorder(func(w, bl Player) { got = [2]Player{w, bl} })
	rec.Ended(finished("g1", a.ID, b.ID, true, "1-0"))

	w, _ := s.Login("alice", "password1")
	l, _ := s.Login("bob", "password1")
	if !(w.Rating > 1500 && l.Rating < 1500 && w.RD < 350 && l.RD < 350) {
		t.Fatalf("after a rated win: alice %+v bob %+v", w, l)
	}
	if got[0].Rating != w.Rating || got[1].Rating != l.Rating {
		t.Fatalf("callback %+v, stored %v / %v", got, w.Rating, l.Rating)
	}
	g, err := s.Game("g1")
	if err != nil || !g.Rated || g.Result != "1-0" || g.Termination != "normal" || !strings.Contains(g.PGN, "Qxf7#") || g.WhiteName != "alice" {
		t.Fatalf("%+v %v", g, err)
	}
}

func TestUnratedOrGuestGamesKeepRatings(t *testing.T) {
	s := open(t)
	a, b := register(t, s, "alice"), register(t, s, "bob")
	rec := s.Recorder(nil)
	rec.Ended(finished("unrated", a.ID, b.ID, false, "1-0"))
	rec.Ended(finished("vsguest", a.ID, 0, true, "1-0")) // rated needs two accounts
	w, _ := s.Login("alice", "password1")
	if w.Rating != 1500 || w.RD != 350 {
		t.Fatalf("%+v", w)
	}
	if g, _ := s.Game("vsguest"); g.Rated || g.BlackName != "" {
		t.Fatalf("%+v", g)
	}
}

func TestGuestOnlyGamesAreNotStored(t *testing.T) {
	s := open(t)
	s.Recorder(nil).Ended(finished("guests", 0, 0, false, "1-0"))
	if _, err := s.Game("guests"); err == nil {
		t.Fatal("a game between two guests was stored")
	}
}

func TestHistoryNewestFirstAndPaged(t *testing.T) {
	s := open(t)
	a, b := register(t, s, "alice"), register(t, s, "bob")
	rec := s.Recorder(nil)
	for _, id := range []string{"g1", "g2", "g3"} {
		rec.Ended(finished(id, a.ID, b.ID, false, "1/2-1/2")) // same second: insertion order breaks the tie
	}
	h, err := s.History(b.ID, 2, 0)
	if err != nil || len(h) != 2 || h[0].ID != "g3" || h[1].ID != "g2" {
		t.Fatalf("%+v %v", h, err)
	}
	if h, _ := s.History(b.ID, 2, 2); len(h) != 1 || h[0].ID != "g1" {
		t.Fatalf("page 2: %+v", h)
	}
}

func TestLeaderboardOnlyRatedPlayersByRating(t *testing.T) {
	s := open(t)
	a, b, c := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol")
	_ = c // never plays: not on the board
	s.Recorder(nil).Ended(finished("g", a.ID, b.ID, true, "0-1"))
	lb, err := s.Leaderboard(10, 0)
	if err != nil || len(lb) != 2 || lb[0].Name != "bob" || lb[1].Name != "alice" {
		t.Fatalf("%+v %v", lb, err)
	}
}

// Review finding: one account in both seats farmed its own rating.
func TestSameAccountBothSidesIsUnrated(t *testing.T) {
	s := open(t)
	a := register(t, s, "alice")
	s.Recorder(nil).Ended(finished("self", a.ID, a.ID, true, "1-0"))
	if p, _ := s.Login("alice", "password1"); p.Rating != 1500 {
		t.Fatalf("rating moved to %v playing itself", p.Rating)
	}
}

// Review finding: the crash-log replay of an already-recorded game must not
// apply the rating change twice.
func TestRecordingTwiceIsANoop(t *testing.T) {
	s := open(t)
	a, b := register(t, s, "alice"), register(t, s, "bob")
	rec := s.Recorder(nil)
	rec.Ended(finished("g", a.ID, b.ID, true, "1-0"))
	once, _ := s.Login("alice", "password1")
	rec.Ended(finished("g", a.ID, b.ID, true, "1-0"))
	twice, _ := s.Login("alice", "password1")
	if once.Rating != twice.Rating {
		t.Fatalf("rating %v then %v", once.Rating, twice.Rating)
	}
}

// Review finding: replay needs the moves and the players' names.
func TestGameKeepsMovesAndNamesForReplay(t *testing.T) {
	s := open(t)
	a, b := register(t, s, "alice"), register(t, s, "bob")
	s.Recorder(nil).Ended(finished("g", a.ID, b.ID, false, "1-0"))
	g, err := s.Game("g")
	if err != nil || strings.Join(g.Moves, " ") != "e2e4 e7e5 f1c4 b8c6 d1h5 g8f6 h5f7" || g.FEN == "" {
		t.Fatalf("%+v %v", g, err)
	}
	if !strings.Contains(g.PGN, `[White "alice"]`) || !strings.Contains(g.PGN, `[Black "bob"]`) {
		t.Fatalf("pgn tags:\n%s", g.PGN)
	}
}

func TestBackupMakesAConsistentCopy(t *testing.T) {
	s := open(t)
	register(t, s, "alice")
	dst := t.TempDir() + "/backup.db"
	if err := s.Backup(dst); err != nil {
		t.Fatal(err)
	}
	b, err := OpenWithCost(dst, 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err := b.Login("alice", "password1"); err != nil {
		t.Fatalf("backup lacks the player: %v", err)
	}
}
