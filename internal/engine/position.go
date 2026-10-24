// Package engine holds the pure chess rules: bitboards, move generation, FEN.
// It must not import networking, UI, or concurrency packages.
package engine

// Squares are 0..63 with a1=0, b1=1, ..., h8=63.
const NoSquare int8 = -1

type Color uint8

const (
	White Color = iota
	Black
)

type Piece uint8

const (
	Pawn Piece = iota
	Knight
	Bishop
	Rook
	Queen
	King
	NoPiece Piece = 255
)

// Castling rights bits.
const (
	CastleWK uint8 = 1 << iota
	CastleWQ
	CastleBK
	CastleBQ
)

type Position struct {
	pieces   [2][6]uint64
	occ      [3]uint64 // white, black, both
	side     Color
	castle   uint8
	ep       int8 // en passant target square or NoSquare
	halfmove int
	fullmove int
	hash     uint64
}

func (p *Position) Side() Color                       { return p.side }
func (p *Position) Halfmove() int                     { return p.halfmove }
func (p *Position) Hash() uint64                      { return p.hash }
func (p *Position) Bitboard(c Color, pc Piece) uint64 { return p.pieces[c][pc] }
func (p *Position) Occupied() uint64                  { return p.occ[2] }
func (p *Position) Pieces(c Color) uint64             { return p.occ[c] }

// PieceAt returns the piece and color on sq, or NoPiece.
func (p *Position) PieceAt(sq int) (Piece, Color) {
	b := uint64(1) << sq
	if p.occ[2]&b == 0 {
		return NoPiece, White
	}
	c := White
	if p.occ[Black]&b != 0 {
		c = Black
	}
	for pc := Pawn; pc <= King; pc++ {
		if p.pieces[c][pc]&b != 0 {
			return pc, c
		}
	}
	return NoPiece, White
}

func (p *Position) put(c Color, pc Piece, sq int) {
	b := uint64(1) << sq
	p.pieces[c][pc] |= b
	p.occ[c] |= b
	p.occ[2] |= b
	p.hash ^= zobPiece[c][pc][sq]
}

func (p *Position) remove(c Color, pc Piece, sq int) {
	b := uint64(1) << sq
	p.pieces[c][pc] &^= b
	p.occ[c] &^= b
	p.occ[2] &^= b
	p.hash ^= zobPiece[c][pc][sq]
}
