package engine

var (
	zobPiece  [2][6][64]uint64
	zobSide   uint64
	zobCastle [16]uint64
	zobEP     [8]uint64 // by file
)

func init() {
	// splitmix64 with a fixed seed: hashes are stable across runs and builds.
	s := uint64(0x9E3779B97F4A7C15)
	next := func() uint64 {
		s += 0x9E3779B97F4A7C15
		z := s
		z = (z ^ z>>30) * 0xBF58476D1CE4E5B9
		z = (z ^ z>>27) * 0x94D049BB133111EB
		return z ^ z>>31
	}
	for c := range zobPiece {
		for pc := range zobPiece[c] {
			for sq := range zobPiece[c][pc] {
				zobPiece[c][pc][sq] = next()
			}
		}
	}
	zobSide = next()
	for i := range zobCastle {
		zobCastle[i] = next()
	}
	for i := range zobEP {
		zobEP[i] = next()
	}
}

// computeHash builds the hash from scratch; MakeMove keeps it incrementally.
func (p *Position) computeHash() uint64 {
	var h uint64
	for c := White; c <= Black; c++ {
		for pc := Pawn; pc <= King; pc++ {
			for b := p.pieces[c][pc]; b != 0; b &= b - 1 {
				h ^= zobPiece[c][pc][lsb(b)]
			}
		}
	}
	if p.side == Black {
		h ^= zobSide
	}
	h ^= zobCastle[p.castle]
	if p.ep != NoSquare {
		h ^= zobEP[p.ep&7]
	}
	return h
}
