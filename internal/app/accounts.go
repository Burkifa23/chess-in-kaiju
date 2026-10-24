package app

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net"
	"strings"
	"sync"
	"time"

	"chessinkaiju/internal/accounts"
	"chessinkaiju/internal/engine"
	"chessinkaiju/internal/match"
	"chessinkaiju/internal/network"
)

// Login and register attempts: a burst of loginBurst, then one per
// loginRefill, per client address and per account name.
const (
	loginBurst  = 5
	loginRefill = 10 * time.Second
	pageSize    = 20
)

func (s *Server) accountRequest(sess *session, p *network.Peer, m network.Msg) {
	st := s.cfg.Accounts
	if st == nil {
		p.Write(errMsg("accounts are not enabled on this server"))
		return
	}
	switch m.T {
	case "register", "login":
		if !accounts.ValidName(m.Name) { // junk never reaches the limiter or the database
			if m.T == "login" {
				p.Write(errMsg(accounts.ErrBadLogin.Error()))
			} else {
				p.Write(errMsg(accounts.ErrBadName.Error()))
			}
			return
		}
		s.mu.Lock()
		busy := s.busy(sess)
		s.mu.Unlock()
		if busy { // switching accounts mid-queue or mid-game would mix up ratings
			p.Write(errMsg("finish or leave your game first"))
			return
		}
		host, _, err := net.SplitHostPort(p.Addr)
		if err != nil {
			host = p.Addr
		}
		now := time.Now()
		nameKey := "name:" + strings.ToLower(m.Name)
		// Every attempt costs the address; only failures cost the name, so
		// nobody can lock a player out of their own correct password.
		if !s.limits.allow("ip:"+host, now) || !s.limits.ok(nameKey, now) {
			p.Write(errMsg("too many attempts; wait a minute and try again"))
			return
		}
		var pl accounts.Player
		if m.T == "register" {
			pl, err = st.Register(m.Name, m.Password)
		} else {
			pl, err = st.Login(m.Name, m.Password)
		}
		if err != nil {
			s.limits.allow(nameKey, now)
			if !errors.Is(err, accounts.ErrBadLogin) && !errors.Is(err, accounts.ErrNameTaken) &&
				!errors.Is(err, accounts.ErrBadName) && !errors.Is(err, accounts.ErrBadPassword) {
				slog.Error("account", "op", m.T, "err", err)
				err = errors.New("account service error")
			}
			p.Write(errMsg(err.Error()))
			return
		}
		// A fresh token now stands for the account: whoever held the guest
		// token (say, from a shared machine) does not get the account with it.
		s.mu.Lock()
		delete(s.sessions, sess.token)
		sess.token = newToken()
		s.sessions[sess.token] = sess
		sess.account = pl
		token := sess.token
		s.mu.Unlock()
		p.Write(network.Msg{T: "account", Token: token, Name: pl.Name, Rating: math.Round(pl.Rating)})

	case "history":
		s.mu.Lock()
		id := sess.account.ID
		s.mu.Unlock()
		if m.Name != "" {
			pl, err := st.PlayerByName(m.Name)
			if err != nil {
				p.Write(errMsg(err.Error()))
				return
			}
			id = pl.ID
		}
		if id == 0 {
			p.Write(errMsg("history needs a name, or log in"))
			return
		}
		games, err := st.History(id, pageSize, max(m.Page, 0)*pageSize)
		if err != nil {
			p.Write(errMsg("history unavailable"))
			return
		}
		reply := network.Msg{T: "history", Page: m.Page, Games: []network.GameInfo{}}
		for _, g := range games {
			reply.Games = append(reply.Games, network.GameInfo{ID: g.ID, White: g.WhiteName, Black: g.BlackName,
				TC: g.TC, Result: g.Result, Termination: g.Termination, Rated: g.Rated, Ended: g.Ended.Unix()})
		}
		p.Write(reply)

	case "game":
		g, err := st.Game(m.GameID)
		if err != nil {
			p.Write(errMsg("no such game"))
			return
		}
		p.Write(network.Msg{T: "game", GameID: g.ID, PGN: g.PGN, White: g.WhiteName, Black: g.BlackName,
			Moves: g.Moves, FENs: positions(g.FEN, g.Moves), State: &match.State{FEN: g.FEN, Result: g.Result}})

	case "leaderboard":
		players, err := st.Leaderboard(pageSize, max(m.Page, 0)*pageSize)
		if err != nil {
			p.Write(errMsg("leaderboard unavailable"))
			return
		}
		reply := network.Msg{T: "leaderboard", Page: m.Page, Players: []network.PlayerInfo{}}
		for _, pl := range players {
			reply.Players = append(reply.Players, network.PlayerInfo{Name: pl.Name, Rating: math.Round(pl.Rating), RD: math.Round(pl.RD)})
		}
		p.Write(reply)
	}
}

// positions replays moves from fen and returns every position, so clients
// without a chess engine can step through a game. It stops at the first move
// that doesn't apply (a corrupt record).
func positions(fen string, moves []string) []string {
	pos, err := engine.ParseFEN(fen)
	if err != nil {
		return nil
	}
	out := []string{pos.FEN()}
	for _, uci := range moves {
		m, ok := pos.ParseUCI(uci)
		if !ok {
			break
		}
		pos.MakeMove(m)
		out = append(out, pos.FEN())
	}
	return out
}

// notifyRatings runs in the room's goroutine when a rated game is recorded:
// it updates the players' sessions and tells whoever is connected.
// ponytail: scans every session; index sessions by account if games end
// faster than this matters.
func (s *Server) notifyRatings(white, black accounts.Player) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.sessions {
		for _, pl := range []accounts.Player{white, black} {
			if sess.account.ID != pl.ID {
				continue
			}
			sess.account = pl
			if sess.peer != nil {
				select { // never block the room on a slow client
				case sess.peer.Send <- network.Msg{T: "rating", Name: pl.Name, Rating: math.Round(pl.Rating)}:
				default:
				}
			}
		}
	}
}

// Matchmake pairs rated players whose rating windows have grown to overlap.
// It runs until ctx ends; a new rated player is also matched at once.
func (s *Server) Matchmake(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.matchRated(ctx)
		}
	}
}

func (s *Server) matchRated(ctx context.Context) {
	var games []*seated
	now := time.Now()
	s.mu.Lock()
	if !s.closing {
		for tc, q := range s.rated {
			for {
				a, b := q.match(now)
				if a == nil {
					break
				}
				g, err := s.seatLocked(match.Config{TC: tc, Rated: true}, [2]*session{a, b})
				if err != nil {
					slog.Error("rated game", "err", err)
					break
				}
				games = append(games, g)
			}
			if len(q.waiting) == 0 {
				delete(s.rated, tc) // time controls are free-form: don't keep empty queues
			}
		}
	}
	s.mu.Unlock()
	for _, g := range games {
		g.launch(ctx, s)
	}
}

func (s *Server) ratedQueue(tc match.TimeControl) *ratedQueue {
	q := s.rated[tc]
	if q == nil {
		q = &ratedQueue{base: 100, step: 50, every: 5 * time.Second}
		s.rated[tc] = q
	}
	return q
}

// ratedQueue pairs players whose ratings are close. Each player accepts
// opponents within base points, widening by step every `every` they wait;
// a pair needs both to accept. Two sessions of one account never pair.
// Not safe for concurrent use: the server holds s.mu.
type ratedQueue struct {
	base, step float64
	every      time.Duration
	waiting    []waiter
}

type waiter struct {
	s      *session
	rating float64
	since  time.Time
}

func (q *ratedQueue) add(s *session, rating float64, now time.Time) {
	q.waiting = append(q.waiting, waiter{s, rating, now})
}

func (q *ratedQueue) has(s *session) bool {
	for _, w := range q.waiting {
		if w.s == s {
			return true
		}
	}
	return false
}

func (q *ratedQueue) remove(s *session) {
	for i, w := range q.waiting {
		if w.s == s {
			q.waiting = append(q.waiting[:i], q.waiting[i+1:]...)
			return
		}
	}
}

func (q *ratedQueue) window(w waiter, now time.Time) float64 {
	return q.base + q.step*math.Floor(float64(now.Sub(w.since))/float64(q.every))
}

// match removes and returns the closest-rated pair that both players'
// windows allow (older player first, so they play white), or nil, nil.
// ponytail: O(n²) over one time control's queue; sort by rating if queues get long.
func (q *ratedQueue) match(now time.Time) (*session, *session) {
	bi, bj, best := -1, -1, math.Inf(1)
	for i := range q.waiting {
		for j := i + 1; j < len(q.waiting); j++ {
			a, b := q.waiting[i], q.waiting[j]
			d := math.Abs(a.rating - b.rating)
			same := a.s.account.ID != 0 && a.s.account.ID == b.s.account.ID
			if !same && d <= min(q.window(a, now), q.window(b, now)) && d < best {
				bi, bj, best = i, j, d
			}
		}
	}
	if bi < 0 {
		return nil, nil
	}
	a, b := q.waiting[bi], q.waiting[bj] // bi < bj: a waited longer (or equally)
	q.waiting = append(q.waiting[:bj], q.waiting[bj+1:]...)
	q.waiting = append(q.waiting[:bi], q.waiting[bi+1:]...)
	return a.s, b.s
}

// limiter is a token bucket per key.
// ponytail: in memory, so limits reset on restart; fine for one server.
type limiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

// ok reports whether key has a token left, without spending it.
func (l *limiter) ok(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[key]
	return b == nil || min(loginBurst, b.tokens+float64(now.Sub(b.last))/float64(loginRefill)) >= 1
}

// allow spends one token from key's bucket, reporting whether there was one.
func (l *limiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[key]
	if b == nil {
		if len(l.buckets) > 100_000 { // forget idle (full) buckets rather than grow forever
			for k, v := range l.buckets {
				if now.Sub(v.last) > loginBurst*loginRefill {
					delete(l.buckets, k)
				}
			}
		}
		b = &bucket{tokens: loginBurst, last: now}
		l.buckets[key] = b
	}
	b.tokens = min(loginBurst, b.tokens+float64(now.Sub(b.last))/float64(loginRefill))
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
