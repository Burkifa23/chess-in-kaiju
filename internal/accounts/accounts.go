// Package accounts stores players (names, password hashes, Glicko-2
// ratings) and finished games in SQLite, via the pure-Go modernc driver so
// the server still builds without cgo.
package accounts

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrBadLogin    = errors.New("wrong name or password")
	ErrNameTaken   = errors.New("that name is taken")
	ErrBadName     = errors.New("names are 3-20 letters, digits or _")
	ErrBadPassword = errors.New("passwords need at least 8 characters")
)

// DefaultIterations is the PBKDF2-SHA256 work factor for new hashes
// (OWASP's 2023 figure). Each hash stores its own count, so it can be raised
// later without locking anyone out.
const DefaultIterations = 600_000

var validName = regexp.MustCompile(`^[A-Za-z0-9_]{3,20}$`)

// migrations run in order, once each; PRAGMA user_version records how many
// have run. Append new ones, never edit old ones.
var migrations = []string{
	`CREATE TABLE players (
		id      INTEGER PRIMARY KEY,
		name    TEXT NOT NULL UNIQUE COLLATE NOCASE,
		pw_hash BLOB NOT NULL,
		salt    BLOB NOT NULL,
		rating  REAL NOT NULL DEFAULT 1500,
		rd      REAL NOT NULL DEFAULT 350,
		vol     REAL NOT NULL DEFAULT 0.06,
		created INTEGER NOT NULL
	);
	CREATE TABLE games (
		id          TEXT PRIMARY KEY,
		white       INTEGER REFERENCES players(id),
		black       INTEGER REFERENCES players(id),
		tc          TEXT NOT NULL,
		result      TEXT NOT NULL,
		termination TEXT NOT NULL,
		pgn         TEXT NOT NULL,
		rated       INTEGER NOT NULL,
		fen         TEXT NOT NULL,
		moves       TEXT NOT NULL,
		ended       INTEGER NOT NULL
	);
	CREATE INDEX games_white ON games(white, ended);
	CREATE INDEX games_black ON games(black, ended);
	CREATE INDEX players_rating ON players(rating);`,
	`ALTER TABLE players ADD COLUMN pw_iter INTEGER NOT NULL DEFAULT 600000;`,
}

type Player struct {
	ID              int64
	Name            string
	Rating, RD, Vol float64
}

type Store struct {
	db   *sql.DB
	iter int // PBKDF2 iterations for new hashes
}

// Open opens (creating if needed) the database at path and brings its schema
// up to date.
func Open(path string) (*Store, error) { return OpenWithCost(path, DefaultIterations) }

// OpenWithCost is Open with a different work factor for new password hashes
// (tests use a small one).
func OpenWithCost(path string, iterations int) (*Store, error) {
	if strings.ContainsAny(path, "?#") { // they would end the file name inside the DSN
		return nil, errors.New("accounts: database path must not contain ? or #")
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	// ponytail: one connection serialises all access; SQLite has one writer
	// anyway. Add a read pool if leaderboard queries ever queue behind writes.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, iter: iterations}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	for ; v < len(migrations); v++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[v]); err != nil {
			tx.Rollback()
			return fmt.Errorf("accounts: migration %d: %w", v+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, v+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// hashSlots caps concurrent password hashing (~0.2 s of a core each), so a
// flood of logins from many addresses can't take every CPU.
var hashSlots = make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2))

func hashPassword(password string, salt []byte, iterations int) []byte {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	h, err := pbkdf2.Key(sha256.New, password, salt, iterations, 32)
	if err != nil { // only for invalid parameters, which are constants here
		panic(err)
	}
	return h
}

// ValidName reports whether name could be an account name, so callers can
// refuse junk before it reaches rate limiters or the database.
func ValidName(name string) bool { return validName.MatchString(name) }

// Backup writes a consistent copy of the database to dst (which must not
// exist), safely while the server keeps running.
func (s *Store) Backup(dst string) error {
	_, err := s.db.Exec(`VACUUM INTO ?`, dst)
	return err
}

// Register creates a player with the starting Glicko-2 rating.
func (s *Store) Register(name, password string) (Player, error) {
	if !validName.MatchString(name) {
		return Player{}, ErrBadName
	}
	if len(password) < 8 {
		return Player{}, ErrBadPassword
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	res, err := s.db.Exec(`INSERT INTO players(name, pw_hash, salt, pw_iter, created) VALUES(?, ?, ?, ?, ?)`,
		name, hashPassword(password, salt, s.iter), salt, s.iter, time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return Player{}, ErrNameTaken
		}
		return Player{}, err
	}
	id, _ := res.LastInsertId()
	return Player{ID: id, Name: name, Rating: 1500, RD: 350, Vol: 0.06}, nil
}

// dummySalt keeps a login for an unknown name as slow as a real one, so
// timing does not reveal which names exist.
var dummySalt = make([]byte, 16)

// Login checks a name (any case) and password.
func (s *Store) Login(name, password string) (Player, error) {
	var p Player
	var hash, salt []byte
	var iter int
	err := s.db.QueryRow(`SELECT id, name, pw_hash, salt, pw_iter, rating, rd, vol FROM players WHERE name = ?`, name).
		Scan(&p.ID, &p.Name, &hash, &salt, &iter, &p.Rating, &p.RD, &p.Vol)
	if errors.Is(err, sql.ErrNoRows) {
		hashPassword(password, dummySalt, s.iter)
		return Player{}, ErrBadLogin
	}
	if err != nil {
		return Player{}, err
	}
	if subtle.ConstantTimeCompare(hashPassword(password, salt, iter), hash) != 1 {
		return Player{}, ErrBadLogin
	}
	return p, nil
}
