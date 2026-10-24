package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net"
	"testing"
	"time"

	"chessinkaiju/internal/match"
	"chessinkaiju/internal/network"
)

// Headless end-to-end harness: real Server and real protocol over net.Pipe.

type simClient struct {
	t     testing.TB
	conn  net.Conn
	r     *bufio.Reader
	token string
	color string
}

func newServer(t testing.TB) (*Server, context.Context) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return New(Config{AIDepth: 2}), ctx
}

func connect(t testing.TB, s *Server, ctx context.Context) *simClient {
	srv, cli := net.Pipe()
	go s.HandlePeer(ctx, network.Wrap(ctx, srv, network.Heartbeat{Ping: 50 * time.Millisecond, Timeout: 2 * time.Second}))
	c := &simClient{t: t, conn: cli, r: bufio.NewReader(cli)}
	t.Cleanup(func() { cli.Close() })
	return c
}

func (c *simClient) send(m network.Msg) {
	c.t.Helper()
	b, _ := json.Marshal(m)
	c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.conn.Write(append(b, '\n')); err != nil {
		c.t.Fatalf("send %s: %v", m.T, err)
	}
}

// recv returns the next non-ping message, answering pings on the way.
func (c *simClient) recv() network.Msg {
	c.t.Helper()
	for {
		c.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		line, err := c.r.ReadBytes('\n')
		if err != nil {
			c.t.Fatalf("recv: %v", err)
		}
		var m network.Msg
		if err := json.Unmarshal(line, &m); err != nil {
			c.t.Fatalf("bad line %q", line)
		}
		if m.T == "ping" {
			go c.conn.Write([]byte(`{"t":"pong"}` + "\n"))
			continue
		}
		return m
	}
}

func (c *simClient) expect(t string) network.Msg {
	c.t.Helper()
	m := c.recv()
	if m.T != t {
		c.t.Fatalf("got %q (%+v), want %q", m.T, m, t)
	}
	return m
}

func (c *simClient) hello(token string) {
	c.t.Helper()
	c.send(network.Msg{T: "hello", Token: token})
	c.token = c.expect("welcome").Token
}

// queue joins matchmaking and returns once the game has started.
func (c *simClient) start() network.Msg {
	c.t.Helper()
	for {
		m := c.recv()
		switch m.T {
		case "queued":
		case "start":
			c.color = m.Color
		case "state":
			return m
		default:
			c.t.Fatalf("unexpected %+v", m)
		}
	}
}

func pvpPair(t *testing.T, s *Server, ctx context.Context, tc string) (white, black *simClient) {
	a, b := connect(t, s, ctx), connect(t, s, ctx)
	a.hello("")
	b.hello("")
	a.send(network.Msg{T: "queue", Mode: "pvp", TC: tc})
	a.expect("queued")
	b.send(network.Msg{T: "queue", Mode: "pvp", TC: tc})
	a.start()
	b.start()
	if a.color == "white" {
		return a, b
	}
	return b, a
}

func TestPvPScholarsMate(t *testing.T) {
	s, ctx := newServer(t)
	w, b := pvpPair(t, s, ctx, "5+0")
	if w.color != "white" || b.color != "black" {
		t.Fatalf("colors %q %q", w.color, b.color)
	}
	var last network.Msg
	for i, mv := range []string{"e2e4", "e7e5", "f1c4", "b8c6", "d1h5", "g8f6", "h5f7"} {
		mover := w
		if i%2 == 1 {
			mover = b
		}
		mover.send(network.Msg{T: "move", UCI: mv})
		w.expect("state")
		last = b.expect("state")
	}
	if last.Status != "checkmate" || last.Result != "1-0" {
		t.Fatalf("status=%q result=%q", last.Status, last.Result)
	}
}

func TestFirstMessageMustBeHello(t *testing.T) {
	s, ctx := newServer(t)
	c := connect(t, s, ctx)
	c.send(network.Msg{T: "move", UCI: "e2e4"})
	c.expect("error")
}

func TestBadRequestsGetErrors(t *testing.T) {
	s, ctx := newServer(t)
	c := connect(t, s, ctx)
	c.hello("")
	for _, m := range []network.Msg{
		{T: "queue", Mode: "chaos", TC: "5+0"},
		{T: "queue", Mode: "pvp", TC: "five"},
		{T: "queue", Mode: "pvp", TC: "0+0"},
		{T: "queue", Mode: "pvp", TC: "999+0"},
		{T: "move", UCI: "e2e4"}, // no game yet
		{T: "launch_missiles"},
	} {
		c.send(m)
		c.expect("error")
	}
}

func TestUnknownTokenGetsFreshSession(t *testing.T) {
	s, ctx := newServer(t)
	c := connect(t, s, ctx)
	c.hello("not-a-real-token")
	if c.token == "" || c.token == "not-a-real-token" {
		t.Fatalf("token %q", c.token)
	}
}

func TestTimeoutOverTheWire(t *testing.T) {
	s, ctx := newServer(t)
	w, _ := pvpPair(t, s, ctx, "0.002+0") // 120 ms
	m := w.expect("state")
	if m.Status != "timeout" || m.Result != "0-1" {
		t.Fatalf("status=%q result=%q", m.Status, m.Result)
	}
}

func TestReconnectRestoresGame(t *testing.T) {
	s, ctx := newServer(t)
	w, b := pvpPair(t, s, ctx, "5+0")
	w.send(network.Msg{T: "move", UCI: "e2e4"})
	w.expect("state")
	b.expect("state")
	b.send(network.Msg{T: "move", UCI: "c7c5"})
	w.expect("state")
	want := b.expect("state").FEN

	w.conn.Close() // white's network drops
	w2 := connect(t, s, ctx)
	w2.hello(w.token)
	if w2.token != w.token {
		t.Fatalf("token changed on reconnect: %q -> %q", w.token, w2.token)
	}
	m := w2.recv()
	for m.T != "state" {
		m = w2.recv()
	}
	if m.FEN != want {
		t.Fatalf("restored %q want %q", m.FEN, want)
	}
	w2.send(network.Msg{T: "move", UCI: "g1f3"}) // and the game goes on
	if m := w2.expect("state"); m.Err != "" || m.Last != "g1f3" {
		t.Fatalf("move after reconnect: %+v", m.State)
	}
}

func TestAIGameCompletes(t *testing.T) {
	s, ctx := newServer(t)
	c := connect(t, s, ctx)
	c.hello("")
	c.send(network.Msg{T: "queue", Mode: "ai", TC: "3+0"})
	m := c.start()
	if c.color != "white" {
		t.Fatalf("color %q", c.color)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for m.Status == "playing" {
		if m.Turn == 0 && m.Err == "" {
			c.send(network.Msg{T: "move", UCI: m.Legal[rng.IntN(len(m.Legal))]})
		}
		m = c.expect("state")
	}
	if m.Result == "" {
		t.Fatalf("game over without result: %+v", m.State)
	}
}

func TestResignAndDrawOverTheWire(t *testing.T) {
	s, ctx := newServer(t)
	w, b := pvpPair(t, s, ctx, "5+0")
	w.send(network.Msg{T: "draw_offer"})
	w.expect("state")
	if m := b.expect("state"); m.DrawOffer != "white" {
		t.Fatalf("draw offer %q", m.DrawOffer)
	}
	b.send(network.Msg{T: "draw_accept"})
	if m := w.expect("state"); m.Status != "agreed" {
		t.Fatalf("status %q", m.Status)
	}

	w, b = pvpPair(t, s, ctx, "5+0")
	b.send(network.Msg{T: "resign"})
	if m := w.expect("state"); m.Status != "resign" || m.Result != "1-0" {
		t.Fatalf("status=%q result=%q", m.Status, m.Result)
	}
}

// Review finding: queue pvp then queue ai seated one session in two rooms.
func TestCannotQueueTwice(t *testing.T) {
	s, ctx := newServer(t)
	c := connect(t, s, ctx)
	c.hello("")
	c.send(network.Msg{T: "queue", Mode: "pvp", TC: "5+0"})
	c.expect("queued")
	c.send(network.Msg{T: "queue", Mode: "ai", TC: "5+0"})
	c.expect("error")
	c.send(network.Msg{T: "queue", Mode: "pvp", TC: "3+0"})
	c.expect("error")

	// still waiting in the first queue: an opponent gets paired with us
	o := connect(t, s, ctx)
	o.hello("")
	o.send(network.Msg{T: "queue", Mode: "pvp", TC: "5+0"})
	c.start()
	if c.color != "white" {
		t.Fatalf("color %q", c.color)
	}
}

func TestQueueWhileInGameRejected(t *testing.T) {
	s, ctx := newServer(t)
	w, _ := pvpPair(t, s, ctx, "5+0")
	w.send(network.Msg{T: "queue", Mode: "ai", TC: "5+0"})
	w.expect("error")
}

// A second connection with the same token takes over; the old one is closed.
func TestTokenTakeoverClosesOldConnection(t *testing.T) {
	s, ctx := newServer(t)
	w, _ := pvpPair(t, s, ctx, "5+0")
	w2 := connect(t, s, ctx)
	w2.hello(w.token)
	w.conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond)) // well under the 2 s heartbeat timeout
	for {
		if _, err := w.r.ReadBytes('\n'); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Fatal("old connection still open after takeover")
			}
			return
		}
	}
}

type vetoE4 struct{ match.NopObserver }

func (vetoE4) Validate(g match.GameView, uci string) error {
	if g.ID == "" {
		return errors.New("room has no id")
	}
	if uci == "e2e4" {
		return errors.New("no e4 here")
	}
	return nil
}

func TestObserverVetoOverTheWire(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(Config{AIDepth: 2, Observer: vetoE4{}})
	w, _ := pvpPair(t, s, ctx, "5+0")
	w.send(network.Msg{T: "move", UCI: "e2e4"})
	if m := w.expect("state"); m.Err != "no e4 here" {
		t.Fatalf("err %q", m.Err)
	}
	w.send(network.Msg{T: "move", UCI: "d2d4"})
	if m := w.expect("state"); m.Err != "" || m.Last != "d2d4" {
		t.Fatalf("%+v", m.State)
	}
}

// A client that restarted only has its token: the server must say again
// which colour it plays before the state.
func TestRejoinResendsColour(t *testing.T) {
	s, ctx := newServer(t)
	_, b := pvpPair(t, s, ctx, "5+0")
	b.conn.Close()
	b2 := connect(t, s, ctx)
	b2.hello(b.token)
	if m := b2.expect("start"); m.Color != "black" {
		t.Fatalf("colour %q", m.Color)
	}
	b2.expect("state")
}

func TestQueueAIWithLevel(t *testing.T) {
	s, ctx := newServer(t)
	c := connect(t, s, ctx)
	c.hello("")
	c.send(network.Msg{T: "queue", Mode: "ai", TC: "5+0", Level: 9})
	c.expect("error")
	c.send(network.Msg{T: "queue", Mode: "ai", TC: "5+0", Level: 1})
	m := c.start()
	c.send(network.Msg{T: "move", UCI: m.Legal[0]})
	c.expect("state") // our move
	if r := c.expect("state"); r.Turn != 0 || r.Last == "" {
		t.Fatalf("level-1 AI did not reply: %+v", r.State)
	}
}
