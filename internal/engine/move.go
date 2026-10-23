package engine

// Move packs everything make/unmake and move ordering need:
//
//	bits 0-5 from, 6-11 to, 12-14 promo piece (0 = none),
//	15-17 moved piece, 18-20 captured piece (7 = none), 21-23 flags.
type Move uint32

const (
	flagEP     = 1 << 21
	flagCastle = 1 << 22
	flagDouble = 1 << 23
	noCapture  = 7
)

func newMove(from, to int, moved, captured Piece) Move {
	return Move(from | to<<6 | int(moved)<<15 | int(captured&7)<<18)
}

func (m Move) From() int       { return int(m & 63) }
func (m Move) To() int         { return int(m >> 6 & 63) }
func (m Move) Moved() Piece    { return Piece(m >> 15 & 7) }
func (m Move) IsCapture() bool { return m>>18&7 != noCapture }

// Captured returns the captured piece type, or NoPiece.
func (m Move) Captured() Piece {
	if c := m >> 18 & 7; c != noCapture {
		return Piece(c)
	}
	return NoPiece
}

// Promo returns the promotion piece, or NoPiece.
func (m Move) Promo() Piece {
	if p := m >> 12 & 7; p != 0 {
		return Piece(p)
	}
	return NoPiece
}

// uciNames[to<<6|from] (the low 12 bits of a Move) is precomputed so String
// does not allocate; every game state lists ~30 legal moves.
var uciNames [4096]string

func init() {
	for i := range uciNames {
		uciNames[i] = SquareName(i&63) + SquareName(i>>6)
	}
}

// String is UCI notation: e2e4, e7e8q.
func (m Move) String() string {
	if m == 0 {
		return "0000"
	}
	s := uciNames[m&4095]
	if pr := m.Promo(); pr != NoPiece {
		s += string(pieceChars[pr])
	}
	return s
}

// MoveList is a fixed-size buffer so generation never touches the heap.
type MoveList struct {
	moves [256]Move
	n     int
}

func (l *MoveList) add(m Move)    { l.moves[l.n] = m; l.n++ }
func (l *MoveList) Len() int      { return l.n }
func (l *MoveList) Moves() []Move { return l.moves[:l.n] }
func (l *MoveList) At(i int) Move { return l.moves[i] }
func (l *MoveList) Swap(i, j int) { l.moves[i], l.moves[j] = l.moves[j], l.moves[i] }

// ParseUCI returns the legal move matching s.
func (p *Position) ParseUCI(s string) (Move, bool) {
	if len(s) != 4 && len(s) != 5 {
		return 0, false
	}
	from, ok1 := ParseSquare(s[0:2])
	to, ok2 := ParseSquare(s[2:4])
	if !ok1 || !ok2 {
		return 0, false
	}
	promo := NoPiece
	if len(s) == 5 {
		i := -1
		for j := 1; j <= 4; j++ { // n b r q
			if pieceChars[j] == s[4] {
				i = j
			}
		}
		if i < 0 {
			return 0, false
		}
		promo = Piece(i)
	}
	var ml MoveList
	p.GenerateLegal(&ml)
	for _, m := range ml.Moves() {
		if m.From() == from && m.To() == to && m.Promo() == promo {
			return m, true
		}
	}
	return 0, false
}
