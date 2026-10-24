package app

import (
	"testing"
	"time"
)

func TestRatedQueueWindowWidensOverTime(t *testing.T) {
	q := ratedQueue{base: 100, step: 50, every: 5 * time.Second}
	t0 := time.Unix(1000, 0)
	a := &session{token: "a"}
	b := &session{token: "b"}
	q.add(a, 1500, t0)
	q.add(b, 1720, t0.Add(time.Second))
	if x, y := q.match(t0.Add(2 * time.Second)); x != nil || y != nil {
		t.Fatal("paired 220 points apart inside a 100-point window")
	}
	// After 12 s the older player's window is 100 + 2*50 = 200: still short of 220.
	if x, _ := q.match(t0.Add(12 * time.Second)); x != nil {
		t.Fatal("paired too early")
	}
	// At 15 s the older player accepts 250 but the newer one (14 s) only 200;
	// at 16 s both accept 250: pair, oldest first.
	if x, _ := q.match(t0.Add(15 * time.Second)); x != nil {
		t.Fatal("paired before the newer player's window covered the gap")
	}
	x, y := q.match(t0.Add(16 * time.Second))
	if x != a || y != b || len(q.waiting) != 0 {
		t.Fatalf("got %v %v, queue %d", x, y, len(q.waiting))
	}
}

func TestRatedQueuePrefersClosestAndRemoves(t *testing.T) {
	q := ratedQueue{base: 100, step: 50, every: 5 * time.Second}
	t0 := time.Unix(0, 0)
	far, near, me := &session{token: "far"}, &session{token: "near"}, &session{token: "me"}
	q.add(far, 1590, t0)
	q.add(near, 1520, t0)
	q.add(me, 1500, t0)
	x, y := q.match(t0)
	if !((x == near && y == me) || (x == me && y == near)) {
		t.Fatalf("paired %s with %s, want me with near", x.token, y.token)
	}
	q.remove(far)
	if len(q.waiting) != 0 {
		t.Fatal("remove left a player waiting")
	}
}

func TestRatedQueueNeverPairsAnAccountWithItself(t *testing.T) {
	q := ratedQueue{base: 100, step: 50, every: 5 * time.Second}
	t0 := time.Unix(0, 0)
	one, two := &session{token: "1"}, &session{token: "2"}
	one.account.ID, two.account.ID = 42, 42
	q.add(one, 1500, t0)
	q.add(two, 1500, t0)
	if x, _ := q.match(t0); x != nil {
		t.Fatal("paired an account with itself")
	}
}
