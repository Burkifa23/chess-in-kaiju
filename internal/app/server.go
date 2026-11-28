// Package app ties connections to games: sessions (so a player can
// reconnect), matchmaking, and room lifecycle.
package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"chessinkaiju/internal/accounts"
	"chessinkaiju/internal/engine"
	"chessinkaiju/internal/engine/ai"
	"chessinkaiju/internal/match"
	"chessinkaiju/internal/network"
	"chessinkaiju/internal/store"
)

type Config struct {
	AIDepth  int             // 0 = match default
	Observer match.Observer  // plugins and persistence; nil = none
	Accounts *accounts.Store // players, ratings and history; nil = guests only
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
	rooms    sync.WaitGroup
	analyses chan struct{} // server-wide analysis budget, so hints can't starve AI games
	closing  bool          // set by Wait: no new rooms during shutdown
	rated    map[match.TimeControl]*ratedQueue
	limits   limiter                          // login/register attempts
	live     map[*match.Room]network.GameInfo // games in progress, for spectators
}

type session struct {
	token     string
	room      *match.Room
	seat      engine.Color
	peer      *network.Peer    // current connection, nil while offline
	states    chan match.State // current connection's inbox from the room
	fen       string           // latest position seen, for "analyze" without a fen
	analyzing bool             // one analysis in flight per session
	vsHuman   bool             // the current room's opponent is a person: no engine help
	account   accounts.Player  // ID 0 = guest
	watching  *match.Room      // the game this connection spectates, nil if none
}

func New(cfg Config) *Server {
	s := &Server{
		cfg:      cfg,
		sessions: map[string]*session{},
		waiting:  map[match.TimeControl]*session{},
		// A quarter of the search slots (at least one) may analyse at once;
		// the rest stay free for AI games, whose clocks are running.
		analyses: make(chan struct{}, max(1, ai.SlotCap()/4)),
		rated:    map[match.TimeControl]*ratedQueue{},
		limits:   limiter{buckets: map[string]*bucket{}},
		live:     map[*match.Room]network.GameInfo{},
	}
	if cfg.Accounts != nil {
		// The recorder goes first: a finished game is in the database before
		// the crash log forgets it, so a crash in between can't lose a result.
		// (A replayed end is harmless: recording a game twice is a no-op.)
		rec := cfg.Accounts.Recorder(s.notifyRatings)
		if cfg.Observer != nil {
			s.cfg.Observer = match.Multi(rec, cfg.Observer)
		} else {
			s.cfg.Observer = rec
		}
	}
	return s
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
	room, seat, acct := sess.room, sess.seat, sess.account
	s.mu.Unlock()
	defer s.detach(sess, states)
	if old != nil {
		old.Close() // the same token connected again: the newest connection wins
	}

	welcome := network.Msg{T: "welcome", Token: sess.token}
	if acct.ID != 0 { // a reconnect of a logged-in session: say so
		welcome.Name, welcome.Rating = acct.Name, math.Round(acct.Rating)
	}
	p.Write(welcome)
	if room != nil && !isDone(room) {
		// Rejoin: a restarted client knows only its token, so say again
		// which side it plays; the room then resends the full state.
		p.Write(network.Msg{T: "start", Color: [2]string{"white", "black"}[seat]})
		room.Do(match.Action{Kind: match.Join, Seat: seat, Out: states})
	}

	for {
		select {
		case m, ok := <-p.Recv:
			if !ok {
				return
			}
			s.handle(ctx, sess, p, m)
		case st := <-states:
			s.mu.Lock()
			sess.fen = st.FEN
			s.mu.Unlock()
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
	case "register", "login", "history", "game", "leaderboard":
		s.accountRequest(sess, p, m)
		return
	case "analyze":
		s.analyze(ctx, sess, p, m)
		return
	case "live":
		s.liveGames(p)
		return
	case "watch":
		s.watch(sess, p, m.GameID)
		return
	case "unwatch":
		s.unwatch(sess)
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

// queue starts a game or joins a waiting list. Checking that the session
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
	if m.Level < 0 || m.Level > 5 || (m.Level > 0 && m.Mode != "ai") {
		p.Write(errMsg("level is 1-5, for games against the AI"))
		return
	}
	if m.Rated && (m.Mode != "pvp" || s.cfg.Accounts == nil) {
		p.Write(errMsg("rated games are player-vs-player, on a server with accounts"))
		return
	}
	s.unwatch(sess) // a spectator who starts playing stops watching

	s.mu.Lock()
	switch {
	case s.closing:
		s.mu.Unlock()
		p.Write(errMsg("server is shutting down"))
		return
	case s.busy(sess):
		s.mu.Unlock()
		p.Write(errMsg("already queued or in a game"))
		return
	case m.Rated && sess.account.ID == 0:
		s.mu.Unlock()
		p.Write(errMsg("log in to play rated games"))
		return
	case m.Rated && s.accountBusy(sess):
		s.mu.Unlock()
		p.Write(errMsg("this account is already queued or playing elsewhere"))
		return
	case m.Rated:
		s.ratedQueue(tc).add(sess, sess.account.Rating, time.Now())
		queued(p)
		s.mu.Unlock()
		s.matchRated(ctx) // the new player may already fit someone's window
		return
	}
	// ponytail: the human is always white against the AI.
	cfg, seats := match.Config{TC: tc, AI: [2]bool{false, true}, AILevel: m.Level}, [2]*session{sess, nil}
	if m.Mode == "pvp" {
		other := s.waiting[tc]
		if other == nil {
			s.waiting[tc] = sess
			queued(p)
			s.mu.Unlock()
			return
		}
		delete(s.waiting, tc)
		cfg, seats = match.Config{TC: tc}, [2]*session{other, sess} // first in the queue plays white
	}
	g, err := s.seatLocked(cfg, seats)
	s.mu.Unlock()
	if err != nil { // only a bad time control can fail, and ParseTC checked it
		p.Write(errMsg(err.Error()))
		return
	}
	g.launch(ctx, s)
}

// queued tells p it is waiting. It is sent under s.mu, before anyone can
// pair with p, so "queued" can never arrive after that game's "start".
func queued(p *network.Peer) {
	select {
	case p.Send <- network.Msg{T: "queued"}:
	default: // a full outbox: the "start" that follows says it all
	}
}

// seated is a room whose sessions have been seated but not yet told.
type seated struct {
	room    *match.Room
	seats   [2]*session
	peers   [2]*network.Peer
	inboxes [2]chan match.State
}

// seatLocked creates the room for cfg and seats the sessions (nil = AI).
// The caller holds s.mu and calls launch after unlocking.
func (s *Server) seatLocked(cfg match.Config, seats [2]*session) (*seated, error) {
	cfg.ID, cfg.AIDepth, cfg.Observer = newToken(), s.cfg.AIDepth, s.cfg.Observer
	for c, ss := range seats {
		if ss != nil {
			cfg.Seats[c], cfg.Accounts[c] = ss.token, ss.account.ID
		}
	}
	room, err := match.New(cfg)
	if err != nil {
		return nil, err
	}
	g := &seated{room: room, seats: seats}
	for c, ss := range seats {
		if ss != nil {
			ss.room, ss.seat, ss.vsHuman = room, engine.Color(c), !cfg.AI[c^1]
			g.peers[c], g.inboxes[c] = ss.peer, ss.states
		}
	}
	s.addLiveLocked(room, cfg, seats)
	s.rooms.Add(1) // under the lock that Wait takes, so shutdown can't miss this room
	return g, nil
}

// launch tells the players their colours and starts the room.
func (g *seated) launch(ctx context.Context, s *Server) {
	for c, pp := range g.peers {
		if pp != nil {
			select { // never stall this player on the opponent's slow socket
			case pp.Send <- network.Msg{T: "start", Color: [2]string{"white", "black"}[c]}:
			default:
			}
		}
	}
	s.run(ctx, g.room, g.seats)
	for c, in := range g.inboxes {
		if in != nil {
			g.room.Do(match.Action{Kind: match.Join, Seat: engine.Color(c), Out: in})
		}
	}
}

// analyze runs the AI on a position (the given fen, or the session's current
// game) and replies with the best move, score and line. It shares the AI slot
// pool with AI games and allows one request in flight per session.
func (s *Server) analyze(ctx context.Context, sess *session, p *network.Peer, m network.Msg) {
	s.mu.Lock()
	fen := sess.fen
	if m.State != nil && m.FEN != "" {
		fen = m.FEN
	}
	// Engine help against a person is cheating, whatever position is asked about.
	cheating := sess.room != nil && !isDone(sess.room) && sess.vsHuman
	cheating = cheating || sess.watching != nil && !isDone(sess.watching) // a spectator could relay it to a player
	busy := sess.analyzing
	if fen != "" && !busy && !cheating {
		sess.analyzing = true
	}
	s.mu.Unlock()
	switch {
	case cheating:
		p.Write(errMsg("no analysis during a game against a person"))
		return
	case busy:
		p.Write(errMsg("analysis already running"))
		return
	case fen == "":
		p.Write(errMsg("analyze needs a fen or a game in progress"))
		return
	}
	select {
	case s.analyses <- struct{}{}:
	default:
		s.mu.Lock()
		sess.analyzing = false
		s.mu.Unlock()
		p.Write(errMsg("analysis busy, try again"))
		return
	}
	done := func() {
		<-s.analyses
		s.mu.Lock()
		sess.analyzing = false
		s.mu.Unlock()
	}
	pos, err := engine.ParseFEN(fen)
	if err == nil && (pos.IsCheckmate() || pos.IsStalemate()) {
		err = errors.New("game is over in that position")
	}
	if err != nil {
		done()
		p.Write(errMsg(err.Error()))
		return
	}
	budget := time.Duration(min(max(m.MS, 50), 2000)) * time.Millisecond
	if m.MS == 0 {
		budget = time.Second
	}
	go func() {
		defer done()
		actx, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		var lines []ai.Result
		ok := ai.WithSlot(actx, func(srch *ai.Searcher) {
			if m.MultiPV > 1 {
				lines = srch.AnalyzeMulti(actx, pos, 64, min(m.MultiPV, 8), nil)
			} else {
				lines = []ai.Result{srch.Analyze(actx, pos, 64, nil)}
			}
		})
		if !ok || len(lines) == 0 {
			p.Write(errMsg("analysis timed out waiting for the engine"))
			return
		}
		pv := func(r ai.Result) (out []string) {
			for _, mv := range r.PV {
				out = append(out, mv.String())
			}
			return out
		}
		r := lines[0]
		reply := network.Msg{T: "analysis", UCI: r.Best.String(), Score: r.ScoreCP, Mate: r.Mate, Depth: r.Depth, PV: pv(r)}
		if m.MultiPV > 1 {
			for _, l := range lines {
				reply.Lines = append(reply.Lines, network.LineInfo{UCI: l.Best.String(), Score: l.ScoreCP, Mate: l.Mate, PV: pv(l)})
			}
		}
		p.Write(reply)
	}()
}

// maxLive caps the live-games list so the reply stays one short message.
const maxLive = 50

// addLiveLocked lists a new room for spectators. Caller holds s.mu.
func (s *Server) addLiveLocked(room *match.Room, cfg match.Config, seats [2]*session) {
	var names [2]string
	for c := range names {
		switch {
		case cfg.AI[c]:
			names[c] = "AI"
		case seats[c] != nil && seats[c].account.ID != 0:
			names[c] = seats[c].account.Name
		default:
			names[c] = "guest"
		}
	}
	tc := cfg.TC
	desc := strconv.FormatFloat(tc.Base.Minutes(), 'f', -1, 64) + "+" + strconv.Itoa(int(tc.Inc.Seconds()))
	if tc.Delay > 0 {
		desc += "d" + strconv.Itoa(int(tc.Delay.Seconds()))
	}
	s.live[room] = network.GameInfo{ID: cfg.ID, White: names[0], Black: names[1], TC: desc, Rated: cfg.Rated}
}

// liveGames replies with the games in progress (at most maxLive).
func (s *Server) liveGames(p *network.Peer) {
	s.mu.Lock()
	games := make([]network.GameInfo, 0, min(len(s.live), maxLive))
	for _, gi := range s.live {
		if len(games) == maxLive {
			break
		}
		games = append(games, gi)
	}
	s.mu.Unlock()
	slices.SortFunc(games, func(a, b network.GameInfo) int { return strings.Compare(a.ID, b.ID) }) // a stable order between refreshes
	p.Write(network.Msg{T: "live", Games: games})
}

// watch makes sess a spectator of game id: it gets "watching" with the
// players' names, then every state of that game until unwatch.
func (s *Server) watch(sess *session, p *network.Peer, id string) {
	s.unwatch(sess)
	s.mu.Lock()
	var room *match.Room
	var info network.GameInfo
	for r, gi := range s.live {
		if gi.ID == id {
			room, info = r, gi
		}
	}
	busy, out := s.busy(sess), sess.states
	if room != nil && !busy {
		sess.watching = room
	}
	s.mu.Unlock()
	switch {
	case busy:
		p.Write(errMsg("already queued or in a game"))
	case room == nil:
		p.Write(errMsg("that game is over"))
	default:
		p.Write(network.Msg{T: "watching", GameID: id, White: info.White, Black: info.Black, TC: info.TC})
		room.Do(match.Action{Kind: match.Watch, Out: out})
	}
}

// unwatch stops sess spectating, if it was.
func (s *Server) unwatch(sess *session) {
	s.mu.Lock()
	room, out := sess.watching, sess.states
	sess.watching = nil
	s.mu.Unlock()
	if room != nil {
		room.Do(match.Action{Kind: match.Unwatch, Out: out})
	}
}

// accountBusy reports whether another session of sess's account is waiting
// or in a live game. Caller holds s.mu.
func (s *Server) accountBusy(sess *session) bool {
	for _, o := range s.sessions {
		if o != sess && o.account.ID == sess.account.ID && s.busy(o) {
			return true
		}
	}
	return false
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
	for _, q := range s.rated {
		if q.has(sess) {
			return true
		}
	}
	return false
}

// run starts the room's goroutine. The caller has already done s.rooms.Add(1).
func (s *Server) run(ctx context.Context, room *match.Room, seats [2]*session) {
	go func() {
		defer s.rooms.Done()
		room.Run(ctx)
		s.roomDone(room, seats)
	}()
}

// Wait blocks until every room has stopped (after ctx is cancelled), so a
// persistence log can be closed with nothing still writing to it. No new
// rooms start once Wait has been called.
func (s *Server) Wait() {
	s.mu.Lock()
	s.closing = true // checked under the same lock as rooms.Add in queue
	s.mu.Unlock()
	s.rooms.Wait()
}

// Restore resumes games recovered from the log: each room continues from its
// last move and clocks, and each player's old token reconnects them. A game
// that cannot be restored is logged and skipped. It returns how many resumed.
func (s *Server) Restore(ctx context.Context, games []store.Game) int {
	n := 0
	for _, g := range games {
		cfg := match.Config{
			ID: g.ID, FEN: g.FEN, TC: g.TC, AI: g.AI, Seats: g.Seats, AIDepth: s.cfg.AIDepth,
			Accounts: g.Accounts, Rated: g.Rated, AILevel: g.AILevel,
			Observer: s.cfg.Observer, Moves: g.Moves, Remaining: g.Remaining, Restored: true,
		}
		room, err := match.New(cfg)
		if err != nil {
			slog.Error("cannot restore game; skipping it", "id", g.ID, "err", err)
			continue
		}
		n++
		var seats [2]*session
		s.mu.Lock()
		for c, tok := range g.Seats {
			if tok != "" && !g.AI[c] {
				seats[c] = &session{token: tok, room: room, seat: engine.Color(c), vsHuman: !g.AI[c^1]}
				if id := g.Accounts[c]; id != 0 && s.cfg.Accounts != nil {
					if pl, err := s.cfg.Accounts.PlayerByID(id); err == nil {
						seats[c].account = pl // still logged in after the restart
					}
				}
				s.sessions[tok] = seats[c]
			}
		}
		s.addLiveLocked(room, cfg, seats)
		s.rooms.Add(1)
		s.mu.Unlock()
		s.run(ctx, room, seats)
	}
	return n
}

func (s *Server) roomDone(room *match.Room, seats [2]*session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.live, room)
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
	for _, q := range s.rated {
		q.remove(sess)
	}
	room, seat, watched := sess.room, sess.seat, sess.watching
	sess.watching = nil
	if room == nil {
		delete(s.sessions, sess.token)
	}
	s.mu.Unlock()
	if watched != nil {
		watched.Do(match.Action{Kind: match.Unwatch, Out: states})
	}
	if room != nil {
		room.Do(match.Action{Kind: match.Leave, Seat: seat, Out: states})
	}
}

// ParseTC reads "minutes+increment[dDelay]" in seconds, e.g. "5+3",
// "0.5+0" or "5+0d3" (3 s US delay).
func ParseTC(s string) (match.TimeControl, error) {
	bad := errors.New(`tc must look like "5+3" or "5+0d3": 0 < minutes <= 180, increment and delay 0-60 seconds`)
	m, rest, ok := strings.Cut(s, "+")
	if !ok {
		return match.TimeControl{}, bad
	}
	inc, delay, hasDelay := strings.Cut(rest, "d")
	mins, err1 := strconv.ParseFloat(m, 64)
	secs, err2 := strconv.Atoi(inc)
	dsecs, err3 := 0, error(nil)
	if hasDelay {
		dsecs, err3 = strconv.Atoi(delay)
	}
	if err1 != nil || err2 != nil || err3 != nil || mins <= 0 || mins > 180 || secs < 0 || secs > 60 || dsecs < 0 || dsecs > 60 {
		return match.TimeControl{}, bad
	}
	return match.TimeControl{
		Base:  time.Duration(mins * float64(time.Minute)),
		Inc:   time.Duration(secs) * time.Second,
		Delay: time.Duration(dsecs) * time.Second,
	}, nil
}

func errMsg(s string) network.Msg { return network.Msg{T: "error", Msg: s} }

func newToken() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}
