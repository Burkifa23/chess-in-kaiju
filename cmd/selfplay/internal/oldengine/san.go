package engine

import "strings"

// SAN returns m (which must be legal here) in standard algebraic notation,
// as PGN uses: e4, Nf3, exd5, O-O, e8=Q, Nbd7, Qxf7#. Not a hot path.
func (p *Position) SAN(m Move) string {
	var sb strings.Builder
	from, to, pc := m.From(), m.To(), m.Moved()
	switch {
	case m&flagCastle != 0 && to&7 == 6:
		sb.WriteString("O-O")
	case m&flagCastle != 0:
		sb.WriteString("O-O-O")
	case pc == Pawn:
		if m.IsCapture() {
			sb.WriteByte(byte('a' + from&7))
			sb.WriteByte('x')
		}
		sb.WriteString(SquareName(to))
		if pr := m.Promo(); pr != NoPiece {
			sb.WriteByte('=')
			sb.WriteByte(pieceChars[pr] - 0x20)
		}
	default:
		sb.WriteByte(pieceChars[pc] - 0x20)
		// Disambiguate against other pieces of the same type that can also reach to.
		var ml MoveList
		p.GenerateLegal(&ml)
		ambiguous, sameFile, sameRank := false, false, false
		for _, o := range ml.Moves() {
			if o.To() == to && o.Moved() == pc && o.From() != from {
				ambiguous = true
				sameFile = sameFile || o.From()&7 == from&7
				sameRank = sameRank || o.From()>>3 == from>>3
			}
		}
		if ambiguous {
			if !sameFile {
				sb.WriteByte(byte('a' + from&7))
			} else if !sameRank {
				sb.WriteByte(byte('1' + from>>3))
			} else {
				sb.WriteString(SquareName(from))
			}
		}
		if m.IsCapture() {
			sb.WriteByte('x')
		}
		sb.WriteString(SquareName(to))
	}
	u := p.MakeMove(m)
	if p.InCheck() {
		if p.hasLegalMove() {
			sb.WriteByte('+')
		} else {
			sb.WriteByte('#')
		}
	}
	p.UnmakeMove(m, u)
	return sb.String()
}
