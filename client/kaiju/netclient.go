package main

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

// Msg mirrors the server protocol (internal/network.Msg plus match.State);
// the client lives in the Kaiju module and cannot import the server packages.
type Msg struct {
	T         string     `json:"t"`
	Token     string     `json:"token,omitempty"`
	Mode      string     `json:"mode,omitempty"`
	TC        string     `json:"tc,omitempty"`
	UCI       string     `json:"uci,omitempty"`
	Msg       string     `json:"msg,omitempty"`
	Color     string     `json:"color,omitempty"`
	FEN       string     `json:"fen,omitempty"`
	Turn      int        `json:"turn,omitempty"`
	WhiteMs   int64      `json:"white_ms,omitempty"`
	BlackMs   int64      `json:"black_ms,omitempty"`
	At        int64      `json:"at,omitempty"`
	Legal     []string   `json:"legal,omitempty"`
	Last      string     `json:"last,omitempty"`
	Status    string     `json:"status,omitempty"`
	Result    string     `json:"result,omitempty"`
	DrawOffer string     `json:"draw_offer,omitempty"`
	Err       string     `json:"err,omitempty"`
	DelayMs   int64      `json:"delay_ms,omitempty"`
	MS        int        `json:"ms,omitempty"` // analyze budget
	Score     int        `json:"score_cp,omitempty"`
	Mate      int        `json:"mate,omitempty"`
	Depth     int        `json:"depth,omitempty"`
	PV        []string   `json:"pv,omitempty"`
	Name      string     `json:"name,omitempty"`
	Password  string     `json:"password,omitempty"`
	Rated     bool       `json:"rated,omitempty"`
	Rating    float64    `json:"rating,omitempty"`
	Level     int        `json:"level,omitempty"`
	MultiPV   int        `json:"multipv,omitempty"`
	Lines     []LineInfo `json:"lines,omitempty"`
	GameID    string     `json:"game_id,omitempty"`
	Page      int        `json:"page,omitempty"`
	Games     []GameInfo `json:"games,omitempty"`
	White     string     `json:"white,omitempty"`
	Black     string     `json:"black,omitempty"`
	Moves     []string   `json:"moves,omitempty"`
	FENs      []string   `json:"fens,omitempty"`
}

// GameInfo is one row of a game history.
type GameInfo struct {
	ID          string `json:"id"`
	White       string `json:"white"` // "" = guest or AI
	Black       string `json:"black"`
	TC          string `json:"tc"`
	Result      string `json:"result"`
	Termination string `json:"termination"`
	Rated       bool   `json:"rated"`
	Ended       int64  `json:"ended"` // unix seconds
}

// LineInfo is one line of a multi-line analysis.
type LineInfo struct {
	UCI   string   `json:"uci"`
	Score int      `json:"score_cp,omitempty"`
	Mate  int      `json:"mate,omitempty"`
	PV    []string `json:"pv"`
}

// Client keeps one server connection alive. Received messages (except
// pings, which it answers) arrive on Inbox; a lost connection is reported as
// {T:"offline"} and retried with Backoff, reusing the session token so the
// server restores the game. If the server no longer knows the token (it
// restarted, or the game ended while we were away) the client gets
// {T:"session_lost"} before the new welcome.
type Client struct {
	Inbox     chan Msg
	TokenFile string      // if set, the session token is kept here so a restarted client rejoins its game
	TLS       *tls.Config // if set, dial TLS (Caddy's :7443) instead of plain TCP
	addr      string
	out       chan Msg
	stop      chan struct{}
	once      sync.Once
	mu        sync.Mutex
	token     string
	backoff   func(int) time.Duration
	timeout   time.Duration // silence longer than this = dead connection (server pings every 5 s)
}

// TLSConfig dials addr's host with certificate checks; insecure skips them
// (a local Caddy with its internal CA only).
func TLSConfig(addr string, insecure bool) *tls.Config {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	return &tls.Config{ServerName: host, InsecureSkipVerify: insecure}
}

func NewClient(addr string) *Client {
	return &Client{addr: addr, Inbox: make(chan Msg, 64), out: make(chan Msg, 16), stop: make(chan struct{}), backoff: Backoff, timeout: 15 * time.Second}
}

// Send queues m for the current connection; it is dropped if the queue is full.
func (c *Client) Send(m Msg) {
	select {
	case c.out <- m:
	default:
	}
}

func (c *Client) Stop() { c.once.Do(func() { close(c.stop) }) }

// Run connects and reconnects until Stop.
func (c *Client) Run() {
	for attempt := 0; ; attempt++ {
		if c.session() {
			attempt = 0 // we got in; the next drop starts the backoff over
		}
		c.deliver(Msg{T: "offline"})
		select {
		case <-c.stop:
			return
		case <-time.After(c.backoff(attempt)):
		}
	}
}

// session runs one connection and reports whether it got past hello.
func (c *Client) session() bool {
	var conn net.Conn
	var err error
	d := &net.Dialer{Timeout: 5 * time.Second}
	if c.TLS != nil {
		conn, err = tls.DialWithDialer(d, "tcp", c.addr, c.TLS)
	} else {
		conn, err = d.Dial("tcp", c.addr)
	}
	if err != nil {
		return false
	}
	defer conn.Close()
	done := make(chan struct{})
	defer close(done)
	go func() { // unblock reads on Stop; exits with the session
		select {
		case <-c.stop:
			conn.Close()
		case <-done:
		}
	}()

	c.mu.Lock()
	if c.token == "" && c.TokenFile != "" {
		if b, err := os.ReadFile(c.TokenFile); err == nil {
			c.token = strings.TrimSpace(string(b))
		}
	}
	hello := Msg{T: "hello", Token: c.token}
	c.mu.Unlock()
	enc := json.NewEncoder(conn)
	send := func(m Msg) bool {
		conn.SetWriteDeadline(time.Now().Add(c.timeout))
		return enc.Encode(m) == nil
	}
	if !send(hello) {
		return false
	}

	readerDone := make(chan struct{})
	pongs := make(chan struct{}, 4)
	welcomed := false
	go func() {
		defer close(readerDone)
		r := bufio.NewReader(conn)
		for {
			conn.SetReadDeadline(time.Now().Add(c.timeout))
			line, err := r.ReadBytes('\n')
			if err != nil {
				return
			}
			var m Msg
			if json.Unmarshal(line, &m) != nil {
				continue
			}
			switch m.T {
			case "ping":
				pongs <- struct{}{}
				continue
			case "welcome":
				if hello.Token != "" && m.Token != hello.Token {
					c.deliver(Msg{T: "session_lost"})
				}
				c.mu.Lock()
				c.token, welcomed = m.Token, true
				if c.TokenFile != "" && m.Token != hello.Token {
					os.WriteFile(c.TokenFile, []byte(m.Token), 0o600) // best effort: losing it only costs a rejoin
				}
				c.mu.Unlock()
			case "account": // login and register rotate the token
				if m.Token != "" {
					c.mu.Lock()
					c.token = m.Token
					if c.TokenFile != "" {
						os.WriteFile(c.TokenFile, []byte(m.Token), 0o600)
					}
					c.mu.Unlock()
				}
			}
			c.deliver(m)
		}
	}()

	for {
		select {
		case <-readerDone:
			c.mu.Lock()
			defer c.mu.Unlock()
			return welcomed
		case <-pongs:
			send(Msg{T: "pong"})
		case m := <-c.out:
			if !send(m) {
				<-readerDone
				return true
			}
		}
	}
}

// deliver never blocks the network: if the game loop falls behind, the
// oldest message is dropped (states are full snapshots anyway).
func (c *Client) deliver(m Msg) {
	for {
		select {
		case c.Inbox <- m:
			return
		default:
			select {
			case <-c.Inbox:
			default:
			}
		}
	}
}
