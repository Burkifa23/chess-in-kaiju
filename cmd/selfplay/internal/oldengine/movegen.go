package engine

import "math/bits"

const (
	rank1 uint64 = 0xFF
	rank8 uint64 = 0xFF << 56
)

func (p *Position) captured(to int) Piece {
	pc, _ := p.PieceAt(to)
	return pc
}

// GeneratePseudo appends every move that obeys piece movement rules,
// including ones that leave the mover's king in check.
func (p *Position) GeneratePseudo(ml *MoveList) {
	ml.n = 0
	us, them := p.side, p.side^1
	own, enemy, occ := p.occ[us], p.occ[them], p.occ[2]
	pcs := &p.pieces[us]

	// Pawns.
	fwd, startRank, promoRank := 8, uint64(0xFF<<8), rank8
	if us == Black {
		fwd, startRank, promoRank = -8, 0xFF<<48, rank1
	}
	for b := pcs[Pawn]; b != 0; b &= b - 1 {
		from := bits.TrailingZeros64(b)
		to := from + fwd
		if occ&(1<<to) == 0 {
			p.addPawn(ml, from, to, NoPiece, promoRank)
			if startRank&(1<<from) != 0 && occ&(1<<(to+fwd)) == 0 {
				ml.add(newMove(from, to+fwd, Pawn, NoPiece) | flagDouble)
			}
		}
		for a := pawnAtt[us][from] & enemy; a != 0; a &= a - 1 {
			to := bits.TrailingZeros64(a)
			p.addPawn(ml, from, to, p.captured(to), promoRank)
		}
		if p.ep != NoSquare && pawnAtt[us][from]&(1<<p.ep) != 0 {
			ml.add(newMove(from, int(p.ep), Pawn, Pawn) | flagEP)
		}
	}

	// Pieces.
	for pc := Knight; pc <= King; pc++ {
		for b := pcs[pc]; b != 0; b &= b - 1 {
			from := bits.TrailingZeros64(b)
			var a uint64
			switch pc {
			case Knight:
				a = knightAtt[from]
			case Bishop:
				a = bishopAtt(from, occ)
			case Rook:
				a = rookAtt(from, occ)
			case Queen:
				a = bishopAtt(from, occ) | rookAtt(from, occ)
			case King:
				a = kingAtt[from]
			}
			for a &^= own; a != 0; a &= a - 1 {
				to := bits.TrailingZeros64(a)
				cap := NoPiece
				if enemy&(1<<to) != 0 {
					cap = p.captured(to)
				}
				ml.add(newMove(from, to, pc, cap))
			}
		}
	}

	// Castling. The landing square is checked by the legality filter.
	if us == White {
		p.addCastle(ml, CastleWK, 4, 6, 0x60, 5)
		p.addCastle(ml, CastleWQ, 4, 2, 0x0E, 3)
	} else {
		p.addCastle(ml, CastleBK, 60, 62, 0x60<<56, 61)
		p.addCastle(ml, CastleBQ, 60, 58, 0x0E<<56, 59)
	}
}

func (p *Position) addPawn(ml *MoveList, from, to int, cap Piece, promoRank uint64) {
	m := newMove(from, to, Pawn, cap)
	if promoRank&(1<<to) == 0 {
		ml.add(m)
		return
	}
	for pr := Queen; pr >= Knight; pr-- {
		ml.add(m | Move(pr)<<12)
	}
}

func (p *Position) addCastle(ml *MoveList, right uint8, from, to int, empty uint64, through int) {
	them := p.side ^ 1
	if p.castle&right == 0 || p.occ[2]&empty != 0 || p.attacked(from, them) || p.attacked(through, them) {
		return
	}
	ml.add(newMove(from, to, King, NoPiece) | flagCastle)
}

// GenerateLegal fills ml with legal moves only.
func (p *Position) GenerateLegal(ml *MoveList) {
	p.GeneratePseudo(ml)
	us := p.side
	n := 0
	for i := 0; i < ml.n; i++ {
		m := ml.moves[i]
		u := p.MakeMove(m)
		if !p.attacked(bits.TrailingZeros64(p.pieces[us][King]), us^1) {
			ml.moves[n] = m
			n++
		}
		p.UnmakeMove(m, u)
	}
	ml.n = n
}

func (p *Position) InCheck() bool {
	return p.attacked(bits.TrailingZeros64(p.pieces[p.side][King]), p.side^1)
}

func (p *Position) hasLegalMove() bool {
	var ml MoveList
	p.GenerateLegal(&ml)
	return ml.n > 0
}

func (p *Position) IsCheckmate() bool { return p.InCheck() && !p.hasLegalMove() }
func (p *Position) IsStalemate() bool { return !p.InCheck() && !p.hasLegalMove() }

// InsufficientMaterial: neither side can ever mate (K vs K, K+minor vs K,
// or only bishops all on one square colour).
func (p *Position) InsufficientMaterial() bool {
	for c := White; c <= Black; c++ {
		if p.pieces[c][Pawn]|p.pieces[c][Rook]|p.pieces[c][Queen] != 0 {
			return false
		}
	}
	knights := p.pieces[White][Knight] | p.pieces[Black][Knight]
	bishops := p.pieces[White][Bishop] | p.pieces[Black][Bishop]
	if bits.OnesCount64(knights|bishops) <= 1 {
		return true
	}
	const dark uint64 = 0xAA55AA55AA55AA55
	return knights == 0 && (bishops&dark == 0 || bishops&^dark == 0)
}

// Perft counts leaf nodes at depth; the standard movegen correctness check.
func Perft(p *Position, depth int) uint64 {
	var ml MoveList
	p.GenerateLegal(&ml)
	if depth <= 1 {
		return uint64(ml.n)
	}
	var n uint64
	for _, m := range ml.Moves() {
		u := p.MakeMove(m)
		n += Perft(p, depth-1)
		p.UnmakeMove(m, u)
	}
	return n
}
