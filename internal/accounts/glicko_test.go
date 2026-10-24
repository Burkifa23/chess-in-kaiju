package accounts

import (
	"math"
	"testing"
)

// The worked example from Glickman, "Example of the Glicko-2 system" (2013):
// a 1500 / RD 200 / vol 0.06 player beats a 1400 (RD 30) and loses to a
// 1550 (RD 100) and a 1700 (RD 300), with tau = 0.5.
func TestGlicko2PaperExample(t *testing.T) {
	r, rd, vol := Glicko2(1500, 200, 0.06, []Outcome{
		{Rating: 1400, RD: 30, Score: 1},
		{Rating: 1550, RD: 100, Score: 0},
		{Rating: 1700, RD: 300, Score: 0},
	})
	if math.Abs(r-1464.06) > 0.01 || math.Abs(rd-151.52) > 0.01 || math.Abs(vol-0.05999) > 0.00001 {
		t.Fatalf("got %.2f / %.2f / %.5f, want 1464.06 / 151.52 / 0.05999", r, rd, vol)
	}
}

func TestGlicko2NoGamesOnlyWidensRD(t *testing.T) {
	r, rd, vol := Glicko2(1500, 200, 0.06, nil)
	if r != 1500 || vol != 0.06 || rd <= 200 || rd > 201 {
		t.Fatalf("%v %v %v", r, rd, vol)
	}
}

func TestGlicko2WinnerGainsLoserLoses(t *testing.T) {
	w, _, _ := Glicko2(1500, 350, 0.06, []Outcome{{Rating: 1500, RD: 350, Score: 1}})
	l, _, _ := Glicko2(1500, 350, 0.06, []Outcome{{Rating: 1500, RD: 350, Score: 0}})
	d, _, _ := Glicko2(1500, 350, 0.06, []Outcome{{Rating: 1500, RD: 350, Score: 0.5}})
	if !(w > 1500 && l < 1500 && math.Abs(d-1500) < 1e-9 && math.Abs((w-1500)-(1500-l)) < 1e-6) {
		t.Fatalf("win %v loss %v draw %v", w, l, d)
	}
}
