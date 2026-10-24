package accounts

import (
	"errors"
	"path/filepath"
	"testing"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := OpenWithCost(filepath.Join(t.TempDir(), "chess.db"), 1000) // the real 600k takes ~0.5 s a hash
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestRegisterThenLogin(t *testing.T) {
	s := open(t)
	p, err := s.Register("Magnus_1", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "Magnus_1" || p.Rating != 1500 || p.RD != 350 || p.ID == 0 {
		t.Fatalf("%+v", p)
	}
	q, err := s.Login("magnus_1", "correct horse") // names are case-insensitive
	if err != nil || q.ID != p.ID || q.Name != "Magnus_1" {
		t.Fatalf("%+v %v", q, err)
	}
}

func TestLoginFailures(t *testing.T) {
	s := open(t)
	s.Register("alice", "password1")
	for _, c := range []struct{ name, pw string }{{"alice", "wrong-pass"}, {"bob", "password1"}} {
		if _, err := s.Login(c.name, c.pw); !errors.Is(err, ErrBadLogin) {
			t.Errorf("%s/%s: err %v, want ErrBadLogin", c.name, c.pw, err)
		}
	}
}

func TestRegisterValidation(t *testing.T) {
	s := open(t)
	s.Register("alice", "password1")
	cases := []struct {
		name, pw string
		want     error
	}{
		{"ALICE", "password1", ErrNameTaken},
		{"al", "password1", ErrBadName},
		{"this_name_is_way_too_long", "password1", ErrBadName},
		{"bad name", "password1", ErrBadName},
		{"bob", "short", ErrBadPassword},
	}
	for _, c := range cases {
		if _, err := s.Register(c.name, c.pw); !errors.Is(err, c.want) {
			t.Errorf("%q: err %v, want %v", c.name, err, c.want)
		}
	}
}

func TestPasswordsAreSaltedHashes(t *testing.T) {
	s := open(t)
	s.Register("alice", "same-password")
	s.Register("bob", "same-password")
	var a, b []byte
	s.db.QueryRow(`SELECT pw_hash FROM players WHERE name='alice'`).Scan(&a)
	s.db.QueryRow(`SELECT pw_hash FROM players WHERE name='bob'`).Scan(&b)
	if len(a) != 32 || string(a) == string(b) || string(a) == "same-password" {
		t.Fatalf("hashes %x %x", a, b)
	}
}

func TestReopenKeepsDataAndSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chess.db")
	s, _ := OpenWithCost(path, 1000)
	s.Register("alice", "password1")
	s.Close()
	s2, err := OpenWithCost(path, 1000) // migrations must not re-run destructively
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if _, err := s2.Login("alice", "password1"); err != nil {
		t.Fatal(err)
	}
	var v int
	s2.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != len(migrations) {
		t.Fatalf("user_version %d, want %d", v, len(migrations))
	}
}

// Each hash records its own work factor, so raising the cost later doesn't
// lock out existing players.
func TestRaisingHashCostKeepsOldPasswords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chess.db")
	s, _ := OpenWithCost(path, 1000)
	s.Register("alice", "password1")
	s.Close()
	s2, err := OpenWithCost(path, 5000) // the server upgraded its cost
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if _, err := s2.Login("alice", "password1"); err != nil {
		t.Fatalf("old hash no longer verifies: %v", err)
	}
	s2.Register("bob", "password1")
	var iter int
	s2.db.QueryRow(`SELECT pw_iter FROM players WHERE name='bob'`).Scan(&iter)
	if iter != 5000 {
		t.Fatalf("new hash stored with %d iterations", iter)
	}
}
