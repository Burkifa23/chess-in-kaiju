package engine

// Undo holds what MakeMove cannot recompute when reversing a move.
type Undo struct {
	castle   uint8
	ep       int8
	halfmove int
	hash     uint64
}

// castleKeep[sq] masks off rights lost when a piece moves from or to sq.
var castleKeep [64]uint8

func init() {
	for i := range castleKeep {
		castleKeep[i] = 0xF
	}
	castleKeep[0] &^= CastleWQ
	castleKeep[7] &^= CastleWK
	castleKeep[4] &^= CastleWK | CastleWQ
	castleKeep[56] &^= CastleBQ
	castleKeep[63] &^= CastleBK
	castleKeep[60] &^= CastleBK | CastleBQ
}

// castleRook returns the rook's from/to for a king castling to kingTo.
func castleRook(kingTo int) (int, int) {
	switch kingTo {
	case 6:
		return 7, 5
	case 2:
		return 0, 3
	case 62:
		return 63, 61
	default: // 58
		return 56, 59
	}
}

// ponytail: the hash includes the ep square whenever it is set, even if no ep capture
// is possible. Threefold detection is then slightly conservative right after a double push.
func (p *Position) MakeMove(m Move) Undo {
	u := Undo{p.castle, p.ep, p.halfmove, p.hash}
	us, them := p.side, p.side^1
	from, to, pc := m.From(), m.To(), m.Moved()

	p.hash ^= zobCastle[p.castle]
	if p.ep != NoSquare {
		p.hash ^= zobEP[p.ep&7]
	}

	if cap := m.Captured(); cap != NoPiece {
		capSq := to
		if m&flagEP != 0 {
			capSq = to - 8
			if us == Black {
				capSq = to + 8
			}
		}
		p.remove(them, cap, capSq)
	}
	p.remove(us, pc, from)
	if pr := m.Promo(); pr != NoPiece {
		p.put(us, pr, to)
	} else {
		p.put(us, pc, to)
	}
	if m&flagCastle != 0 {
		rf, rt := castleRook(to)
		p.remove(us, Rook, rf)
		p.put(us, Rook, rt)
	}

	p.castle &= castleKeep[from] & castleKeep[to]
	p.ep = NoSquare
	if m&flagDouble != 0 {
		p.ep = int8((from + to) / 2)
		p.hash ^= zobEP[p.ep&7]
	}
	p.hash ^= zobCastle[p.castle]

	if pc == Pawn || m.IsCapture() {
		p.halfmove = 0
	} else {
		p.halfmove++
	}
	if us == Black {
		p.fullmove++
	}
	p.side = them
	p.hash ^= zobSide
	return u
}

func (p *Position) UnmakeMove(m Move, u Undo) {
	p.side ^= 1
	us, them := p.side, p.side^1
	from, to, pc := m.From(), m.To(), m.Moved()
	if us == Black {
		p.fullmove--
	}
	if m&flagCastle != 0 {
		rf, rt := castleRook(to)
		p.remove(us, Rook, rt)
		p.put(us, Rook, rf)
	}
	if pr := m.Promo(); pr != NoPiece {
		p.remove(us, pr, to)
	} else {
		p.remove(us, pc, to)
	}
	p.put(us, pc, from)
	if cap := m.Captured(); cap != NoPiece {
		capSq := to
		if m&flagEP != 0 {
			capSq = to - 8
			if us == Black {
				capSq = to + 8
			}
		}
		p.put(them, cap, capSq)
	}
	p.castle, p.ep, p.halfmove, p.hash = u.castle, u.ep, u.halfmove, u.hash
}

// MakeNullMove passes the turn without moving, for null-move pruning.
// Never call it while in check.
func (p *Position) MakeNullMove() Undo {
	u := Undo{p.castle, p.ep, p.halfmove, p.hash}
	if p.ep != NoSquare {
		p.hash ^= zobEP[p.ep&7]
		p.ep = NoSquare
	}
	p.halfmove = 0 // repetitions cannot span a pass
	p.side ^= 1
	p.hash ^= zobSide
	return u
}

func (p *Position) UnmakeNullMove(u Undo) {
	p.side ^= 1
	p.castle, p.ep, p.halfmove, p.hash = u.castle, u.ep, u.halfmove, u.hash
}
