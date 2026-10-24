package engine

import (
	"math/rand/v2"
	"testing"
)

// walk is the obvious square-by-square slider reference.
func walk(sq int, occ uint64, dirs [][2]int) uint64 {
	var a uint64
	for _, d := range dirs {
		for f, r := sq&7+d[0], sq>>3+d[1]; f >= 0 && f < 8 && r >= 0 && r < 8; f, r = f+d[0], r+d[1] {
			a |= 1 << (r*8 + f)
			if occ&(1<<(r*8+f)) != 0 {
				break
			}
		}
	}
	return a
}

func TestSliderAttacksMatchWalk(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	rook := [][2]int{{0, 1}, {1, 0}, {0, -1}, {-1, 0}}
	bishop := [][2]int{{1, 1}, {-1, 1}, {1, -1}, {-1, -1}}
	for i := 0; i < 20000; i++ {
		sq := rng.IntN(64)
		occ := rng.Uint64() & rng.Uint64() // ~25% density
		if i%3 == 0 {
			occ &= rng.Uint64() // sparser boards too
		}
		if got, want := RookAttacks(sq, occ), walk(sq, occ, rook); got != want {
			t.Fatalf("rook %s occ %#x: got %#x want %#x", SquareName(sq), occ, got, want)
		}
		if got, want := BishopAttacks(sq, occ), walk(sq, occ, bishop); got != want {
			t.Fatalf("bishop %s occ %#x: got %#x want %#x", SquareName(sq), occ, got, want)
		}
	}
}
