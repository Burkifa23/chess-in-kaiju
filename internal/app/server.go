// Package app ties connections to games: sessions (so a player can
// reconnect), matchmaking, and room lifecycle.
package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"chessinkaiju/internal/engine"
	"chessinkaiju/internal/match"
	"chessinkaiju/internal/network"
)

type Config struct {
	AIDepth int // 0 = match default
}

// DefaultGCPercent is the server's GOGC. The live heap is small (~85 MB at
// 5,000 rooms) and each GC cycle mostly re-marks connection state, so fewer
// cycles cut GC CPU from ~5% (GOGC=100) to ~2-3% (measured by TestManyRooms).
// Peak heap is roughly live x 3, about 0.25 GB at that load.
const DefaultGCPercent = 200

// ponytail: one mutex over all sessions and queues; shard if it ever shows in a profile.
type Server struct {
	cfg      Config
	mu       sync.Mutex
	sessions map[string]*session
	waiting  map[match.TimeControl]*session
}

type session struct {
	token  string
	room   *match.Room
	seat   engine.Color
	peer   *network.Peer    // current connection, nil while offline
	states chan match.State // current connection's inbox from the room
}

func New(cfg Config) *Server {
	return &Server{cfg: cfg, sessions: map[string]*session{}, waiting: map[match.TimeControl]*session{}}
}

// HandlePeer serves one connection until it closes. The first message must be hello.
func (s *Server) HandlePeer(ctx context.Context, p *network.Peer) {
	defer p.Close()
	first, ok := <-p.Recv
	if !ok {
		return
	}
	if first.T != "hello" {
		p.Write(errMsg("first message must be hello"))
		return
	}

	states := make(chan match.State, 4)
	s.mu.Lock()
	sess := s.sessions[first.Token]
	if sess == nil {
		sess = &session{token: newToken()}
		s.sessions[sess.token] = sess
	}
	old := sess.peer
	sess.peer, sess.states = p, states
	room, seat := sess.room, sess.seat
	s.mu.Unlock()
	defer s.detach(sess, states)
	if old != nil {
		old.Close() // the same token connected again: the newest connection wins
	}

	p.Write(network.Msg{T: "welcome", Token: sess.token})
	if room != nil {
		room.Do(match.Action{Kind: match.Join, Seat: seat, Out: states}) // reconnect: room resends full state
	}

	for {
		select {
		case m, ok := <-p.Recv:
			if !ok {
				return
			}
			s.handle(ctx, sess, p, m)
		case st := <-states:
			p.Write(network.Msg{T: "state", State: &st})
		case <-ctx.Done():
			return
		}
	}
}

func (s *Server) handle(ctx context.Context, sess *session, p *network.Peer, m network.Msg) {
	var kind match.ActionKind
	switch m.T {
	case "queue":
		s.queue(ctx, sess, p, m)
		return
	case "move":
		kind = match.MoveAction
	case "resign":
		kind = match.Resign
	case "draw_offer":
		kind = match.OfferDraw
	case "draw_accept":
		kind = match.AcceptDraw
	default:
		p.Write(errMsg("unknown message " + strconv.Quote(m.T)))
		return
	}
	s.mu.Lock()
	room, seat := sess.room, sess.seat
	s.mu.Unlock()
	if room == nil || isDone(room) {
		p.Write(errMsg("not in a game"))
		return
	}
	room.Do(match.Action{Kind: kind, Seat: seat, UCI: m.UCI})
}

func isDone(r *match.Room) bool {
	select {
	case <-r.Done():
		return true
	default:
		return false
	}
}

// queue starts a game or joins the waiting list. Checking that the session
// is free, pairing, and seating happen under one lock, so a session can
// never be waiting twice or sit in two rooms.
func (s *Server) queue(ctx context.Context, sess *session, p *network.Peer, m network.Msg) {
	tc, err := ParseTC(m.TC)
	if err != nil {
		p.Write(errMsg(err.Error()))
		return
	}
	if m.Mode != "ai" && m.Mode != "pvp" {
		p.Write(errMsg(`mode must be "ai" or "pvp"`))
		return
	}

	s.mu.Lock()
	if s.busy(sess) {
		s.mu.Unlock()
		p.Write(errMsg("already queued or in a game"))
		return
	}
	// ponytail: the human is always white against the AI.
	cfg, seats := match.Config{TC: tc, AI: [2]bool{false, true}, AIDepth: s.cfg.AIDepth}, [2]*session{sess, nil}
	if m.Mode == "pvp" {
		other := s.waiting[tc]
		if other == nil {
			s.waiting[tc] = sess
			s.mu.Unlock()
			p.Write(network.Msg{T: "queued"})
			return
		}
		delete(s.waiting, tc)
		cfg, seats = match.Config{TC: tc}, [2]*session{other, sess} // first in the queue plays white
	}
	room, err := match.New(cfg)
	if err != nil { // only a bad time control can fail, and ParseTC checked it
		s.mu.Unlock()
		p.Write(errMsg(err.Error()))
		return
	}
	var peers [2]*network.Peer
	var inboxes [2]chan match.State
	for c, ss := range seats {
		if ss != nil {
			ss.room, ss.seat = room, engine.Color(c)
			peers[c], inboxes[c] = ss.peer, ss.states
		}
	}
	s.mu.Unlock()

	for c, pp := range peers {
		if pp != nil {
			select { // never stall this player on the opponent's slow socket
			case pp.Send <- network.Msg{T: "start", Color: [2]string{"white", "black"}[c]}:
			default:
			}
		}
	}
	go func() {
		room.Run(ctx)
		s.roomDone(room, seats)
	}()
	for c, in := range inboxes {
		if in != nil {
			room.Do(match.Action{Kind: match.Join, Seat: engine.Color(c), Out: in})
		}
	}
}

// busy reports whether sess is waiting or in a live game. Caller holds s.mu.
func (s *Server) busy(sess *session) bool {
	if sess.room != nil && !isDone(sess.room) {
		return true
	}
	for _, w := range s.waiting {
		if w == sess {
			return true
		}
	}
	return false
}

func (s *Server) roomDone(room *match.Room, seats [2]*session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range seats {
		if sess != nil && sess.room == room {
			sess.room = nil
			if sess.peer == nil {
				delete(s.sessions, sess.token)
			}
		}
	}
}

// detach runs when a connection ends. The session survives while its game
// does, so the player can reconnect with the token.
func (s *Server) detach(sess *session, states chan match.State) {
	s.mu.Lock()
	if sess.states != states { // a newer connection already took over
		s.mu.Unlock()
		return
	}
	sess.peer, sess.states = nil, nil
	for tc, w := range s.waiting {
		if w == sess {
			delete(s.waiting, tc)
		}
	}
	room, seat := sess.room, sess.seat
	if room == nil {
		delete(s.sessions, sess.token)
	}
	s.mu.Unlock()
	if room != nil {
		room.Do(match.Action{Kind: match.Leave, Seat: seat, Out: states})
	}
}

// ParseTC reads "minutes+increment_seconds", e.g. "5+3" or "0.5+0".
func ParseTC(s string) (match.TimeControl, error) {
	bad := errors.New(`tc must look like "5+3": 0 < minutes <= 180, 0 <= increment seconds <= 60`)
	m, inc, ok := strings.Cut(s, "+")
	if !ok {
		return match.TimeControl{}, bad
	}
	mins, err1 := strconv.ParseFloat(m, 64)
	secs, err2 := strconv.Atoi(inc)
	if err1 != nil || err2 != nil || mins <= 0 || mins > 180 || secs < 0 || secs > 60 {
		return match.TimeControl{}, bad
	}
	return match.TimeControl{Base: time.Duration(mins * float64(time.Minute)), Inc: time.Duration(secs) * time.Second}, nil
}

func errMsg(s string) network.Msg { return network.Msg{T: "error", Msg: s} }

func newToken() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}
