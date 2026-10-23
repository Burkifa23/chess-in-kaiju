package main

// Pure client logic, no Kaiju imports, so it is unit-tested in the
// chessinkaiju module and copied unchanged into the Kaiju build.

import (
	"errors"
	"math"
	"strings"
	"time"
)

// SquareSize is one square's edge in world units. The board lies on the
// y=0 plane centred on the origin; the camera looks from +Z toward -Z.
const SquareSize float32 = 1

// SquareCenter returns the world x,z of square sq (a1=0 ... h8=63).
// flip renders the board from black's side.
func SquareCenter(sq int, flip bool) (x, z float32) {
	f, r := float32(sq&7), float32(sq>>3)
	if flip {
		return (3.5 - f) * SquareSize, (r - 3.5) * SquareSize
	}
	return (f - 3.5) * SquareSize, (3.5 - r) * SquareSize
}

// SquareAt is the inverse of SquareCenter for any point on the board plane.
func SquareAt(x, z float32, flip bool) (int, bool) {
	fx, fz := float64(x/SquareSize), float64(z/SquareSize)
	f, r := math.Floor(fx+4), math.Floor(4-fz)
	if flip {
		f, r = math.Floor(4-fx), math.Floor(fz+4)
	}
	if f < 0 || f > 7 || r < 0 || r > 7 {
		return 0, false
	}
	return int(r)*8 + int(f), true
}

// ParsePlacement reads the piece field of a FEN into a board of piece
// letters (0 = empty), indexed a1=0 ... h8=63.
func ParsePlacement(fen string) ([64]byte, error) {
	var b [64]byte
	field, _, _ := strings.Cut(fen, " ")
	ranks := strings.Split(field, "/")
	if len(ranks) != 8 {
		return b, errors.New("fen: need 8 ranks")
	}
	for i, row := range ranks {
		file := 0
		for j := 0; j < len(row); j++ {
			ch := row[j]
			switch {
			case ch >= '1' && ch <= '8':
				file += int(ch - '0')
			case strings.IndexByte("pnbrqkPNBRQK", ch) >= 0 && file < 8:
				b[(7-i)*8+file] = ch
				file++
			default:
				return b, errors.New("fen: bad placement")
			}
		}
		if file != 8 {
			return b, errors.New("fen: bad rank length")
		}
	}
	return b, nil
}

// Selector turns two clicks (piece, then target) into a UCI move, using
// the legal move list the server sends with every state.
type Selector struct {
	legal   []string
	sel     int // selected square + 1, so the zero value means "none"
	targets []int
}

func squareOf(s string) int { return int(s[1]-'1')*8 + int(s[0]-'a') }

// SetLegal replaces the legal moves (nil when it is not our turn) and clears the selection.
func (s *Selector) SetLegal(moves []string) {
	s.legal = moves
	s.clear()
}

func (s *Selector) clear() { s.sel, s.targets = 0, s.targets[:0] }

// Selected is the selected square, or -1.
func (s *Selector) Selected() int { return s.sel - 1 }

func (s *Selector) Targets() []int { return s.targets }

// Click handles a click on sq and returns a move once one is complete.
// ponytail: promotions always pick a queen; add a picker when anyone asks for underpromotion.
func (s *Selector) Click(sq int) (string, bool) {
	if from := s.Selected(); from >= 0 {
		for _, m := range s.legal {
			if squareOf(m[:2]) == from && squareOf(m[2:4]) == sq && (len(m) == 4 || m[4] == 'q') {
				s.clear()
				return m, true
			}
		}
	}
	s.clear()
	for _, m := range s.legal {
		if squareOf(m[:2]) == sq {
			s.sel = sq + 1
			if t := squareOf(m[2:4]); len(s.targets) == 0 || s.targets[len(s.targets)-1] != t {
				s.targets = append(s.targets, t)
			}
		}
	}
	return "", false
}

// Backoff is the wait before reconnect attempt n (0-based): 0.5 s doubling, capped at 8 s.
func Backoff(n int) time.Duration {
	if n > 4 {
		n = 4
	}
	return 500 * time.Millisecond << n
}
