package accounts

import (
	"database/sql"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"chessinkaiju/internal/engine"
	"chessinkaiju/internal/match"
	"chessinkaiju/internal/pgn"
)

// GameRecord is a finished game. History rows leave PGN, FEN and Moves empty.
type GameRecord struct {
	ID                   string
	White, Black         int64 // account ids, 0 = guest or AI
	WhiteName, BlackName string
	TC                   string
	Result, Termination  string
	PGN                  string
	FEN                  string   // start position
	Moves                []string // UCI, for replay
	Rated                bool
	Ended                time.Time
}

// Recorder is a match.Observer that stores every finished game with at least
// one account in it and, for rated games, updates both ratings in the same
// transaction. onRated (may be nil) gets both players' new ratings.
type Recorder struct {
	match.NopObserver
	s       *Store
	onRated func(white, black Player)
}

func (s *Store) Recorder(onRated func(white, black Player)) *Recorder {
	return &Recorder{s: s, onRated: onRated}
}

// Ended runs in the room's goroutine once per game.
func (r *Recorder) Ended(g match.GameView) {
	a := g.Config.Accounts
	if a[0] == 0 && a[1] == 0 {
		return // two guests (or a guest and the AI): nothing to keep
	}
	w, b, rated, err := r.s.record(g)
	if err != nil {
		slog.Error("record game", "id", g.ID, "err", err)
		return
	}
	if rated && r.onRated != nil {
		r.onRated(w, b)
	}
}

func (s *Store) record(g match.GameView) (w, b Player, rated bool, err error) {
	a := g.Config.Accounts
	// One account in both seats would rate itself: never rated.
	rated = g.Config.Rated && a[0] != 0 && a[1] != 0 && a[0] != a[1]
	tx, err := s.db.Begin()
	if err != nil {
		return w, b, false, err
	}
	defer tx.Rollback()
	var seen int
	tx.QueryRow(`SELECT COUNT(*) FROM games WHERE id=?`, g.ID).Scan(&seen)
	if seen > 0 { // already recorded (e.g. the crash log replayed its end): apply nothing twice
		return w, b, false, nil
	}
	for c, id := range a {
		if id == 0 {
			continue
		}
		p, err := player(tx, id)
		if err != nil {
			return w, b, false, err
		}
		if c == 0 {
			w = p
		} else {
			b = p
		}
	}
	text, err := pgn.RenderNamed(g, time.Now(), w.Name, b.Name)
	if err != nil {
		return w, b, false, err
	}
	fen := g.Config.FEN
	if fen == "" {
		fen = engine.StartFEN
	}
	if rated {
		ws := map[string]float64{"1-0": 1, "0-1": 0}[g.State.Result]
		if g.State.Result == "1/2-1/2" {
			ws = 0.5
		}
		// Both updates use the other player's rating from before this game.
		nw, nb := w, b
		nw.Rating, nw.RD, nw.Vol = Glicko2(w.Rating, w.RD, w.Vol, []Outcome{{b.Rating, b.RD, ws}})
		nb.Rating, nb.RD, nb.Vol = Glicko2(b.Rating, b.RD, b.Vol, []Outcome{{w.Rating, w.RD, 1 - ws}})
		w, b = nw, nb
		for _, p := range []Player{w, b} {
			if _, err := tx.Exec(`UPDATE players SET rating=?, rd=?, vol=? WHERE id=?`, p.Rating, p.RD, p.Vol, p.ID); err != nil {
				return w, b, false, err
			}
		}
	}
	_, err = tx.Exec(`INSERT INTO games(id, white, black, tc, result, termination, pgn, rated, fen, moves, ended) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		g.ID, nullID(a[0]), nullID(a[1]), formatTC(g.Config.TC), g.State.Result, pgn.Termination(g.State.Status), text, rated,
		fen, strings.Join(g.Moves, " "), time.Now().Unix())
	if err != nil {
		return w, b, false, err
	}
	return w, b, rated, tx.Commit()
}

func player(tx *sql.Tx, id int64) (Player, error) {
	p := Player{ID: id}
	err := tx.QueryRow(`SELECT name, rating, rd, vol FROM players WHERE id=?`, id).Scan(&p.Name, &p.Rating, &p.RD, &p.Vol)
	return p, err
}

func nullID(id int64) sql.NullInt64 { return sql.NullInt64{Int64: id, Valid: id != 0} }

// formatTC writes a time control the way players type it: "5+3", "5+0d3".
func formatTC(tc match.TimeControl) string {
	s := strconv.FormatFloat(tc.Base.Minutes(), 'f', -1, 64) + "+" + strconv.Itoa(int(tc.Inc.Seconds()))
	if tc.Delay > 0 {
		s += "d" + strconv.Itoa(int(tc.Delay.Seconds()))
	}
	return s
}

const gameCols = `g.id, COALESCE(g.white,0), COALESCE(g.black,0), COALESCE(pw.name,''), COALESCE(pb.name,''),
	g.tc, g.result, g.termination, g.rated, g.ended`
const gameJoin = `FROM games g LEFT JOIN players pw ON pw.id=g.white LEFT JOIN players pb ON pb.id=g.black`

func scanGame(row interface{ Scan(...any) error }, extra ...any) (GameRecord, error) {
	var g GameRecord
	var ended int64
	err := row.Scan(append([]any{&g.ID, &g.White, &g.Black, &g.WhiteName, &g.BlackName,
		&g.TC, &g.Result, &g.Termination, &g.Rated, &ended}, extra...)...)
	g.Ended = time.Unix(ended, 0)
	return g, err
}

// Game returns one finished game with its PGN, start position and moves.
func (s *Store) Game(id string) (GameRecord, error) {
	var text, fen, moves string
	g, err := scanGame(s.db.QueryRow(`SELECT `+gameCols+`, g.pgn, g.fen, g.moves `+gameJoin+` WHERE g.id=?`, id), &text, &fen, &moves)
	g.PGN, g.FEN, g.Moves = text, fen, strings.Fields(moves)
	return g, err
}

// History lists a player's games, newest first.
func (s *Store) History(playerID int64, limit, offset int) ([]GameRecord, error) {
	rows, err := s.db.Query(`SELECT `+gameCols+` `+gameJoin+`
		WHERE g.white=? OR g.black=? ORDER BY g.ended DESC, g.rowid DESC LIMIT ? OFFSET ?`,
		playerID, playerID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GameRecord
	for rows.Next() {
		g, err := scanGame(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// Leaderboard lists players who have played a rated game, best first.
func (s *Store) Leaderboard(limit, offset int) ([]Player, error) {
	rows, err := s.db.Query(`SELECT id, name, rating, rd, vol FROM players WHERE rd < 350
		ORDER BY rating DESC, name LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Player
	for rows.Next() {
		var p Player
		if err := rows.Scan(&p.ID, &p.Name, &p.Rating, &p.RD, &p.Vol); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PlayerByID looks a player up, e.g. to restore a session after a restart.
func (s *Store) PlayerByID(id int64) (Player, error) {
	p := Player{ID: id}
	err := s.db.QueryRow(`SELECT name, rating, rd, vol FROM players WHERE id=?`, id).Scan(&p.Name, &p.Rating, &p.RD, &p.Vol)
	return p, err
}

// PlayerByName looks a player up for history requests by name.
func (s *Store) PlayerByName(name string) (Player, error) {
	var p Player
	err := s.db.QueryRow(`SELECT id, name, rating, rd, vol FROM players WHERE name=?`, name).Scan(&p.ID, &p.Name, &p.Rating, &p.RD, &p.Vol)
	if err == sql.ErrNoRows {
		return p, fmt.Errorf("no player %q", name)
	}
	return p, err
}
