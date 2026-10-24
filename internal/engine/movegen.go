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
func (p *Position) GeneratePseudo(ml *MoveList) { p.genPseudo(ml, true) }

// GenerateCaptures fills ml with the legal captures and promotions only, for quiescence search.
func (p *Position) GenerateCaptures(ml *MoveList) {
	p.genPseudo(ml, false)
	p.filterLegal(ml)
}

func (p *Position) genPseudo(ml *MoveList, quiets bool) {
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
		if occ&(1<<to) == 0 && (quiets || promoRank&(1<<to) != 0) {
			p.addPawn(ml, from, to, NoPiece, promoRank)
			if quiets && startRank&(1<<from) != 0 && occ&(1<<(to+fwd)) == 0 {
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
			a &^= own
			if !quiets {
				a &= enemy
			}
			for ; a != 0; a &= a - 1 {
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
	if !quiets {
		return
	}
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

// GenerateLegal fills ml with legal moves only. A move can only expose the
// king if the king moves, the mover is pinned, it is en passant, or the king
// is already in check; only those are verified with make/unmake.
func (p *Position) GenerateLegal(ml *MoveList) {
	p.GeneratePseudo(ml)
	p.filterLegal(ml)
}

func (p *Position) filterLegal(ml *MoveList) {
	us := p.side
	k := bits.TrailingZeros64(p.pieces[us][King])
	risky := p.pinned(k) | 1<<k
	check := p.attacked(k, us^1)
	n := 0
	for i := 0; i < ml.n; i++ {
		m := ml.moves[i]
		if check || m&flagEP != 0 || risky&(1<<m.From()) != 0 {
			u := p.MakeMove(m)
			illegal := p.attacked(bits.TrailingZeros64(p.pieces[us][King]), us^1)
			p.UnmakeMove(m, u)
			if illegal {
				continue
			}
		}
		ml.moves[n] = m
		n++
	}
	ml.n = n
}

// pinned returns the side to move's pieces that stand alone between their
// king on k and an enemy slider.
func (p *Position) pinned(k int) uint64 {
	them := &p.pieces[p.side^1]
	enemy := p.occ[p.side^1]
	snipers := rookAtt(k, enemy)&(them[Rook]|them[Queen]) | bishopAtt(k, enemy)&(them[Bishop]|them[Queen])
	var pins uint64
	for ; snipers != 0; snipers &= snipers - 1 {
		b := between[k][bits.TrailingZeros64(snipers)] & p.occ[2]
		if b&(b-1) == 0 {
			pins |= b & p.occ[p.side]
		}
	}
	return pins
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
