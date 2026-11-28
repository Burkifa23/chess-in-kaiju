package main

// Pure client logic, no Kaiju imports, so it is unit-tested in the
// chessinkaiju module and copied unchanged into the Kaiju build.

import (
	"errors"
	"fmt"
	"math"
	"slices"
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
	promo   string // "e7e8" while the promotion picker is open
}

func squareOf(s string) int { return int(s[1]-'1')*8 + int(s[0]-'a') }

// SetLegal replaces the legal moves (nil when it is not our turn) and clears the selection.
func (s *Selector) SetLegal(moves []string) {
	s.legal = moves
	s.clear()
}

func (s *Selector) clear() { s.sel, s.targets, s.promo = 0, s.targets[:0], "" }

// Promoting reports whether a click chose a square with several promotion
// moves, so the caller must ask Promote for the piece.
func (s *Selector) Promoting() bool { return s.promo != "" }

// Promote finishes a pending promotion with piece (q, r, b or n).
func (s *Selector) Promote(piece byte) (string, bool) {
	mv := s.promo + string(piece)
	if s.promo == "" || !slices.Contains(s.legal, mv) {
		return "", false
	}
	s.clear()
	return mv, true
}

// Selected is the selected square, or -1.
func (s *Selector) Selected() int { return s.sel - 1 }

func (s *Selector) Targets() []int { return s.targets }

// Click handles a click on sq and returns a move once one is complete.
// A target with several promotion moves opens the picker instead (Promoting).
func (s *Selector) Click(sq int) (string, bool) {
	if from := s.Selected(); from >= 0 && s.promo == "" {
		var found []string
		for _, m := range s.legal {
			if squareOf(m[:2]) == from && squareOf(m[2:4]) == sq {
				found = append(found, m)
			}
		}
		switch {
		case len(found) == 1:
			s.clear()
			return found[0], true
		case len(found) > 1:
			s.promo = found[0][:4]
			return "", false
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

// Menu is the main menu's state: the time-control presets and the chosen one.
type Menu struct {
	Presets []string
	Sel     int
	Level   int  // AI difficulty, 1-5
	Rated   bool // queue rated PvP (needs a login)
}

// NewMenu starts on tc, adding it to the presets if it is not one of them.
func NewMenu(tc string) Menu {
	m := Menu{Presets: []string{"1+0", "3+2", "5+3", "10+0", "5+0d3"}, Level: 3}
	if m.Sel = slices.Index(m.Presets, tc); m.Sel < 0 {
		m.Presets, m.Sel = append(m.Presets, tc), len(m.Presets)
	}
	return m
}

func (m *Menu) Select(i int) {
	if i >= 0 && i < len(m.Presets) {
		m.Sel = i
	}
}

func (m *Menu) TC() string { return m.Presets[m.Sel] }

// SetLevel picks the AI difficulty; values outside 1-5 are ignored.
func (m *Menu) SetLevel(n int) {
	if n >= 1 && n <= 5 {
		m.Level = n
	}
}

// LevelName is the menu label for AI level n (1-5).
func LevelName(n int) string {
	return [...]string{"", "Beginner", "Casual", "Club", "Expert", "Master"}[n]
}

// Screen is what the HUD shows over the board.
type Screen int

const (
	ScreenMenu     Screen = iota // choose mode and time control
	ScreenWaiting                // queued, no game yet
	ScreenGame                   // clocks and game buttons
	ScreenOver                   // result panel, until "New game"
	ScreenLogin                  // name and password
	ScreenHistory                // list of past games
	ScreenReplay                 // stepping through one past game
	ScreenJoin                   // Wi-Fi games found, and an address box
	ScreenWatch                  // live games to spectate
	ScreenSpectate               // watching someone else's game
)

// ScreenOf is ScreenFor plus the menu's sub-views ("login", "history",
// "replay", "join", "watch", "spectate"); a game in progress, or its result, always wins.
func ScreenOf(view, color, queued string, over bool) Screen {
	if s := ScreenFor(color, queued, over); s != ScreenMenu {
		return s
	}
	return map[string]Screen{"login": ScreenLogin, "history": ScreenHistory, "replay": ScreenReplay, "join": ScreenJoin, "watch": ScreenWatch, "spectate": ScreenSpectate}[view]
}

// BackView is where Back leads from a menu sub-view: a replay returns to
// the history list, a watched game to the live list, everything else to the main menu.
func BackView(view string) string {
	return map[string]string{"replay": "history", "spectate": "watch"}[view]
}

// Replay steps through a finished game's positions (fens[0] = start).
type Replay struct {
	FENs  []string
	Moves []string
	Ply   int // index into FENs
}

// NewReplay starts at the final position.
func NewReplay(fens, moves []string) *Replay {
	return &Replay{FENs: fens, Moves: moves, Ply: max(len(fens)-1, 0)}
}

func (r *Replay) Step(d int) { r.Ply = min(max(r.Ply+d, 0), max(len(r.FENs)-1, 0)) }

func (r *Replay) FEN() string {
	if len(r.FENs) == 0 {
		return ""
	}
	return r.FENs[r.Ply]
}

// Last is the move that led to the current position, "" at the start.
func (r *Replay) Last() string {
	if r.Ply == 0 || r.Ply > len(r.Moves) {
		return ""
	}
	return r.Moves[r.Ply-1]
}

func (r *Replay) Label() string { return fmt.Sprintf("move %d of %d", r.Ply, len(r.FENs)-1) }

// HintText is the notice for an analysis reply: the best move, then any other lines.
func HintText(m Msg) string {
	score := func(cp, mate int) string {
		if mate != 0 {
			return fmt.Sprintf("mate in %d", mate)
		}
		return fmt.Sprintf("%+.2f", float64(cp)/100)
	}
	s := fmt.Sprintf("hint: %s (%s, depth %d)", m.UCI, score(m.Score, m.Mate), m.Depth)
	for _, l := range m.Lines {
		if l.UCI != m.UCI {
			s += fmt.Sprintf(", %s (%s)", l.UCI, score(l.Score, l.Mate))
		}
	}
	return s
}

// ScreenFor picks the screen. over is set when a game ends and cleared by "New game".
func ScreenFor(color, queued string, over bool) Screen {
	switch {
	case over:
		return ScreenOver
	case color != "":
		return ScreenGame
	case queued != "":
		return ScreenWaiting
	}
	return ScreenMenu
}

// Clocks are the clocks of s, elapsed after it arrived: the side to move's
// clock runs, except during the per-move delay.
func Clocks(s Msg, elapsed time.Duration) (w, b int64) {
	w, b = s.WhiteMs, s.BlackMs
	if s.Status != "playing" {
		return w, b
	}
	el := max(elapsed.Milliseconds()-s.DelayMs, 0)
	if s.Turn == 0 {
		return max(w-el, 0), b
	}
	return w, max(b-el, 0)
}

func ClockText(ms int64) string { return fmt.Sprintf("%d:%02d", ms/60000, ms/1000%60) }

// LowTime reports the clock crossing 10 s, so the warning sounds once.
func LowTime(prev, cur int64) bool { return prev >= 10000 && cur < 10000 }

// GameOverText is the result panel's headline and reason.
func GameOverText(status, result string) (head, reason string) {
	if status == "aborted" { // the server shut down; the game is restored when it comes back
		return "Game interrupted", "the server stopped; it resumes when you reconnect"
	}
	head = map[string]string{"1-0": "White wins", "0-1": "Black wins"}[result]
	if head == "" {
		head = "Draw"
	}
	reason = map[string]string{
		"timeout": "on time", "resign": "by resignation", "agreed": "by agreement",
		"threefold": "threefold repetition", "fifty": "fifty-move rule",
		"insufficient": "insufficient material",
	}[status]
	if reason == "" {
		reason = status // checkmate, stalemate
	}
	return head, reason
}

// InCheck reports whether the king of the given colour is attacked on b.
func InCheck(b [64]byte, white bool) bool {
	king, side := byte('k'), byte(0x20) // attackers are white (upper case) when our king is black
	if white {
		king, side = 'K', 0
	}
	ks := slices.Index(b[:], king)
	if ks < 0 {
		return false
	}
	kf, kr := ks&7, ks>>3
	at := func(f, r int) byte {
		if f < 0 || f > 7 || r < 0 || r > 7 {
			return 1 // off the board: blocks, attacks nothing
		}
		return b[r*8+f]
	}
	enemy := func(ch byte, kinds string) bool {
		return ch > 1 && (ch&0x20) != side && strings.IndexByte(kinds, ch|0x20) >= 0
	}
	pawnDir := 1 // a black pawn attacks downward, so it sits above a white king
	if !white {
		pawnDir = -1
	}
	for _, d := range [][2]int{{-1, pawnDir}, {1, pawnDir}} {
		if enemy(at(kf+d[0], kr+d[1]), "p") {
			return true
		}
	}
	for _, d := range [][2]int{{1, 2}, {2, 1}, {2, -1}, {1, -2}, {-1, -2}, {-2, -1}, {-2, 1}, {-1, 2}} {
		if enemy(at(kf+d[0], kr+d[1]), "n") {
			return true
		}
	}
	for i, d := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}, {1, 1}, {1, -1}, {-1, 1}, {-1, -1}} {
		slider := "rq"
		if i >= 4 {
			slider = "bq"
		}
		for n := 1; ; n++ {
			ch := at(kf+d[0]*n, kr+d[1]*n)
			if (n == 1 && enemy(ch, "k")) || enemy(ch, slider) {
				return true
			}
			if ch != 0 {
				break
			}
		}
	}
	return false
}

// Sound is a game event worth a sound effect.
type Sound int

const (
	SoundNone Sound = iota
	SoundMove
	SoundCapture
	SoundCheck
	SoundOver
	SoundLowTime
)

// MoveEvent classifies the change from state prev to cur. The first state
// (nothing before it) and repeats of the same position are not events.
func MoveEvent(prev, cur Msg) Sound {
	if prev.FEN == "" {
		return SoundNone
	}
	if prev.Status == "playing" && cur.Status != "playing" {
		return SoundOver
	}
	if cur.FEN == prev.FEN {
		return SoundNone
	}
	pb, err1 := ParsePlacement(prev.FEN)
	cb, err2 := ParsePlacement(cur.FEN)
	switch {
	case err1 != nil || err2 != nil:
		return SoundNone
	case InCheck(cb, cur.Turn == 0):
		return SoundCheck
	case count(cb) < count(pb):
		return SoundCapture
	}
	return SoundMove
}

func count(b [64]byte) (n int) {
	for _, ch := range b {
		if ch != 0 {
			n++
		}
	}
	return n
}

// Captured is the square and piece that move uci takes on board prev,
// including en passant.
func Captured(prev [64]byte, uci string) (int, byte, bool) {
	from, to := squareOf(uci[:2]), squareOf(uci[2:4])
	if prev[to] != 0 {
		return to, prev[to], true
	}
	if prev[from]|0x20 == 'p' && from&7 != to&7 { // diagonal pawn move to an empty square
		sq := from&^7 | to&7
		return sq, prev[sq], prev[sq] != 0
	}
	return 0, 0, false
}

// Ease maps animation time t in [0,1] to progress: a cubic ease-out, clamped.
func Ease(t float32) float32 {
	t = min(max(t, 0), 1)
	u := 1 - t
	return 1 - u*u*u
}

// Views are the presets as the HUD shows them.
func (m *Menu) Views() []Preset {
	out := make([]Preset, len(m.Presets))
	for i, p := range m.Presets {
		out[i] = Preset{Label: p, Sel: i == m.Sel}
	}
	return out
}

// OrbitTarget is the point the camera orbits and looks at: the board, a
// little toward the player.
var OrbitTarget = [3]float32{0, 0, 0.5}

// Orbit is the camera around OrbitTarget: right-drag turns it, the scroll
// wheel zooms. Angles are in degrees; yaw 0 is the player's side (+Z).
type Orbit struct{ Yaw, Pitch, Dist float64 }

// NewOrbit is the starting view, the camera at (0, 9, 9).
func NewOrbit() Orbit {
	return Orbit{Pitch: math.Atan2(9, 8.5) * 180 / math.Pi, Dist: math.Hypot(9, 8.5)}
}

// Drag turns the camera by a mouse movement in pixels. The pitch stays
// between 10° (just above the table) and 85° (short of overhead, where the
// view would flip).
func (o *Orbit) Drag(dx, dy float32) {
	o.Yaw = math.Mod(o.Yaw+float64(dx)*0.3, 360)
	o.Pitch = min(max(o.Pitch+float64(dy)*0.3, 10), 85)
}

// Zoom moves the camera in (s > 0) or out by 10% per scroll step, within 6-25 units.
func (o *Orbit) Zoom(s float32) { o.Dist = min(max(o.Dist*math.Pow(0.9, float64(s)), 6), 25) }

// Eye is the camera position.
func (o Orbit) Eye() (x, y, z float32) {
	yaw, pitch := o.Yaw*math.Pi/180, o.Pitch*math.Pi/180
	flat := o.Dist * math.Cos(pitch)
	return OrbitTarget[0] + float32(flat*math.Sin(yaw)), OrbitTarget[1] + float32(o.Dist*math.Sin(pitch)), OrbitTarget[2] + float32(flat*math.Cos(yaw))
}
