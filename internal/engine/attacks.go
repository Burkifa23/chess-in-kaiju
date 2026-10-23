package engine

import "math/bits"

var (
	knightAtt [64]uint64
	kingAtt   [64]uint64
	pawnAtt   [2][64]uint64 // squares a pawn of that color on sq attacks
	rays      [8][64]uint64
)

// Ray directions. The first four increase the square index, so the nearest
// blocker is the lowest set bit; the last four use the highest.
const (
	dirN = iota
	dirE
	dirNE
	dirNW
	dirS
	dirW
	dirSE
	dirSW
)

var dirDelta = [8][2]int{{0, 1}, {1, 0}, {1, 1}, {-1, 1}, {0, -1}, {-1, 0}, {1, -1}, {-1, -1}} // file, rank

func init() {
	onBoard := func(f, r int) bool { return f >= 0 && f < 8 && r >= 0 && r < 8 }
	for sq := 0; sq < 64; sq++ {
		f, r := sq&7, sq>>3
		set := func(b *uint64, df, dr int) {
			if onBoard(f+df, r+dr) {
				*b |= 1 << ((r+dr)*8 + f + df)
			}
		}
		for _, d := range [][2]int{{1, 2}, {2, 1}, {2, -1}, {1, -2}, {-1, -2}, {-2, -1}, {-2, 1}, {-1, 2}} {
			set(&knightAtt[sq], d[0], d[1])
		}
		for _, d := range dirDelta {
			set(&kingAtt[sq], d[0], d[1])
		}
		set(&pawnAtt[White][sq], -1, 1)
		set(&pawnAtt[White][sq], 1, 1)
		set(&pawnAtt[Black][sq], -1, -1)
		set(&pawnAtt[Black][sq], 1, -1)
		for d, dd := range dirDelta {
			for ff, rr := f+dd[0], r+dd[1]; onBoard(ff, rr); ff, rr = ff+dd[0], rr+dd[1] {
				rays[d][sq] |= 1 << (rr*8 + ff)
			}
		}
	}
}

// ponytail: classical ray attacks; switch to magic bitboards if profiling shows sliders dominate.
func rayAtt(d, sq int, occ uint64) uint64 {
	a := rays[d][sq]
	if b := a & occ; b != 0 {
		var blocker int
		if d < dirS {
			blocker = bits.TrailingZeros64(b)
		} else {
			blocker = 63 - bits.LeadingZeros64(b)
		}
		a ^= rays[d][blocker]
	}
	return a
}

func rookAtt(sq int, occ uint64) uint64 {
	return rayAtt(dirN, sq, occ) | rayAtt(dirE, sq, occ) | rayAtt(dirS, sq, occ) | rayAtt(dirW, sq, occ)
}

func bishopAtt(sq int, occ uint64) uint64 {
	return rayAtt(dirNE, sq, occ) | rayAtt(dirNW, sq, occ) | rayAtt(dirSE, sq, occ) | rayAtt(dirSW, sq, occ)
}

// attacked reports whether color by attacks sq.
func (p *Position) attacked(sq int, by Color) bool {
	pc := &p.pieces[by]
	occ := p.occ[2]
	return pawnAtt[by^1][sq]&pc[Pawn] != 0 ||
		knightAtt[sq]&pc[Knight] != 0 ||
		kingAtt[sq]&pc[King] != 0 ||
		bishopAtt(sq, occ)&(pc[Bishop]|pc[Queen]) != 0 ||
		rookAtt(sq, occ)&(pc[Rook]|pc[Queen]) != 0
}
