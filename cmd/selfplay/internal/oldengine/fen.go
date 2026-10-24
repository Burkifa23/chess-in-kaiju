package engine

import (
	"errors"
	"fmt"
	"math/bits"
	"strconv"
	"strings"
)

const StartFEN = "rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"

const pieceChars = "pnbrqk"

func lsb(b uint64) int { return bits.TrailingZeros64(b) }

func SquareName(sq int) string { return string([]byte{byte('a' + sq&7), byte('1' + sq>>3)}) }

func ParseSquare(s string) (int, bool) {
	if len(s) != 2 || s[0] < 'a' || s[0] > 'h' || s[1] < '1' || s[1] > '8' {
		return 0, false
	}
	return int(s[1]-'1')*8 + int(s[0]-'a'), true
}

func ParseFEN(fen string) (*Position, error) {
	f := strings.Fields(fen)
	if len(f) != 6 {
		return nil, errors.New("fen: need 6 fields")
	}
	p := &Position{ep: NoSquare}
	ranks := strings.Split(f[0], "/")
	if len(ranks) != 8 {
		return nil, errors.New("fen: need 8 ranks")
	}
	for i, r := range ranks {
		rank, file := 7-i, 0
		for _, ch := range r {
			switch {
			case ch >= '1' && ch <= '8':
				file += int(ch - '0')
			case strings.ContainsRune(pieceChars, ch|0x20):
				if file > 7 {
					return nil, fmt.Errorf("fen: rank %d too long", rank+1)
				}
				c := White
				if ch >= 'a' {
					c = Black
				}
				sq := rank*8 + file
				if p.occ[2]&(1<<sq) != 0 {
					return nil, errors.New("fen: square occupied twice")
				}
				p.put(c, Piece(strings.IndexRune(pieceChars, ch|0x20)), sq)
				file++
			default:
				return nil, fmt.Errorf("fen: bad char %q", ch)
			}
		}
		if file != 8 {
			return nil, fmt.Errorf("fen: rank %d has %d files", rank+1, file)
		}
	}
	if bits.OnesCount64(p.pieces[White][King]) != 1 || bits.OnesCount64(p.pieces[Black][King]) != 1 {
		return nil, errors.New("fen: each side needs exactly one king")
	}
	if (p.pieces[White][Pawn]|p.pieces[Black][Pawn])&0xFF000000000000FF != 0 {
		return nil, errors.New("fen: pawn on back rank")
	}
	switch f[1] {
	case "w":
	case "b":
		p.side = Black
	default:
		return nil, errors.New("fen: bad side to move")
	}
	if f[2] != "-" {
		for _, ch := range f[2] {
			i := strings.IndexRune("KQkq", ch)
			if i < 0 || p.castle&(1<<i) != 0 {
				return nil, errors.New("fen: bad castling field")
			}
			p.castle |= 1 << i
		}
	}
	// Each right needs its king and rook on their home squares.
	for i, sqs := range [4][2]int{{4, 7}, {4, 0}, {60, 63}, {60, 56}} {
		c := Color(i / 2)
		if p.castle&(1<<i) != 0 && (p.pieces[c][King]&(1<<sqs[0]) == 0 || p.pieces[c][Rook]&(1<<sqs[1]) == 0) {
			return nil, errors.New("fen: castling right without king and rook at home")
		}
	}
	if p.attacked(lsb(p.pieces[p.side^1][King]), p.side) {
		return nil, errors.New("fen: side not to move is in check")
	}
	if f[3] != "-" {
		// The target must be empty, on the right rank, with the pawn that just
		// double-pushed directly beyond it.
		sq, ok := ParseSquare(f[3])
		rank, pawnSq, them := 5, sq-8, Black
		if p.side == Black {
			rank, pawnSq, them = 2, sq+8, White
		}
		if !ok || sq>>3 != rank || p.occ[2]&(1<<sq) != 0 || p.pieces[them][Pawn]&(1<<pawnSq) == 0 {
			return nil, errors.New("fen: bad en passant square")
		}
		p.ep = int8(sq)
	}
	var err error
	if p.halfmove, err = strconv.Atoi(f[4]); err != nil || p.halfmove < 0 {
		return nil, errors.New("fen: bad halfmove clock")
	}
	if p.fullmove, err = strconv.Atoi(f[5]); err != nil || p.fullmove < 1 {
		return nil, errors.New("fen: bad fullmove number")
	}
	p.hash = p.computeHash()
	return p, nil
}

func (p *Position) FEN() string {
	var sb strings.Builder
	sb.Grow(92) // longest legal FEN, so the builder allocates exactly once
	for rank := 7; rank >= 0; rank-- {
		empty := 0
		for file := 0; file < 8; file++ {
			pc, c := p.PieceAt(rank*8 + file)
			if pc == NoPiece {
				empty++
				continue
			}
			if empty > 0 {
				sb.WriteByte(byte('0' + empty))
				empty = 0
			}
			ch := pieceChars[pc]
			if c == White {
				ch -= 0x20
			}
			sb.WriteByte(ch)
		}
		if empty > 0 {
			sb.WriteByte(byte('0' + empty))
		}
		if rank > 0 {
			sb.WriteByte('/')
		}
	}
	if p.side == White {
		sb.WriteString(" w ")
	} else {
		sb.WriteString(" b ")
	}
	if p.castle == 0 {
		sb.WriteByte('-')
	}
	for i := 0; i < 4; i++ {
		if p.castle&(1<<i) != 0 {
			sb.WriteByte("KQkq"[i])
		}
	}
	sb.WriteByte(' ')
	if p.ep == NoSquare {
		sb.WriteByte('-')
	} else {
		sb.WriteString(SquareName(int(p.ep)))
	}
	var num [20]byte
	sb.WriteByte(' ')
	sb.Write(strconv.AppendInt(num[:0], int64(p.halfmove), 10))
	sb.WriteByte(' ')
	sb.Write(strconv.AppendInt(num[:0], int64(p.fullmove), 10))
	return sb.String()
}
