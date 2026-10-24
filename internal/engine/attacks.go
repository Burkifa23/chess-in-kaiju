package engine

import "math/bits"

var (
	knightAtt [64]uint64
	kingAtt   [64]uint64
	pawnAtt   [2][64]uint64 // squares a pawn of that color on sq attacks
	rays      [8][64]uint64
	between   [64][64]uint64 // squares strictly between two aligned squares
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
	for a := 0; a < 64; a++ {
		for d := range rays {
			for r := rays[d][a]; r != 0; r &= r - 1 {
				b := bits.TrailingZeros64(r)
				between[a][b] = rays[d][a] &^ rays[d][b] &^ (1 << b)
			}
		}
	}
	initMagics()
}

// rayAtt is the classical ray lookup; init uses it to fill the magic tables.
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

// magic maps the relevant blockers of a slider on one square to a perfect
// hash index into att ("fancy" magic bitboards).
type magic struct {
	mask, mul uint64
	shift     uint8
	att       []uint64
}

var rookMagic, bishopMagic [64]magic

func rookAtt(sq int, occ uint64) uint64 {
	m := &rookMagic[sq]
	return m.att[(occ&m.mask)*m.mul>>m.shift]
}

func bishopAtt(sq int, occ uint64) uint64 {
	m := &bishopMagic[sq]
	return m.att[(occ&m.mask)*m.mul>>m.shift]
}

// RookAttacks and BishopAttacks are the squares a slider on sq reaches given
// the occupied set occ, including the first blocker in each direction.
func RookAttacks(sq int, occ uint64) uint64   { return rookAtt(sq, occ) }
func BishopAttacks(sq int, occ uint64) uint64 { return bishopAtt(sq, occ) }

func KnightAttacks(sq int) uint64        { return knightAtt[sq] }
func KingAttacks(sq int) uint64          { return kingAtt[sq] }
func PawnAttacks(c Color, sq int) uint64 { return pawnAtt[c][sq] }

// initMagics searches for magic multipliers with a fixed-seed generator, so
// the tables are identical on every run (a few ms at startup).
func initMagics() {
	s := uint64(0x2545F4914F6CDD1D) // xorshift64 seed
	rnd := func() uint64 { s ^= s << 13; s ^= s >> 7; s ^= s << 17; return s }
	var occs, refs [4096]uint64
	var epoch [4096]int
	try := 0
	for _, kind := range []struct {
		tab  *[64]magic
		dirs [4]int
	}{{&rookMagic, [4]int{dirN, dirE, dirS, dirW}}, {&bishopMagic, [4]int{dirNE, dirNW, dirSE, dirSW}}} {
		for sq := 0; sq < 64; sq++ {
			var mask uint64
			for _, d := range kind.dirs { // each ray minus its edge square
				r := rays[d][sq]
				if r == 0 {
					continue
				}
				if d < dirS {
					r &^= 1 << (63 - bits.LeadingZeros64(r))
				} else {
					r &= r - 1
				}
				mask |= r
			}
			n := 0
			for sub := uint64(0); ; { // every subset of mask (carry-rippler)
				occs[n], refs[n] = sub, 0
				for _, d := range kind.dirs {
					refs[n] |= rayAtt(d, sq, sub)
				}
				n++
				if sub = (sub - mask) & mask; sub == 0 {
					break
				}
			}
			nbits := bits.OnesCount64(mask)
			m := magic{mask: mask, shift: uint8(64 - nbits), att: make([]uint64, 1<<nbits)}
		search:
			for {
				m.mul = rnd() & rnd() & rnd() // sparse candidates find magics fastest
				if bits.OnesCount64((mask*m.mul)>>56) < 6 {
					continue
				}
				try++
				for i := 0; i < n; i++ {
					idx := occs[i] * m.mul >> m.shift
					if epoch[idx] != try {
						epoch[idx], m.att[idx] = try, refs[i]
					} else if m.att[idx] != refs[i] {
						continue search
					}
				}
				break
			}
			kind.tab[sq] = m
		}
	}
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
