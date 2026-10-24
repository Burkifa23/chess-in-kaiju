// Package network moves messages between the server and clients:
// newline-delimited JSON over TCP, or JSON/CBOR over WebSocket (ws.go),
// with a ping/pong heartbeat either way.
package network

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"time"

	"chessinkaiju/internal/match"
)

// maxLine caps one incoming message; anything longer drops the connection.
const maxLine = 64 * 1024

// Msg is every message in both directions. T names the kind; a "state"
// message carries the embedded match.State fields at the top level.
type Msg struct {
	T     string `json:"t"`
	Token string `json:"token,omitempty"`
	Mode  string `json:"mode,omitempty"` // queue: "ai" or "pvp"
	TC    string `json:"tc,omitempty"`   // queue: "minutes+increment_seconds", e.g. "5+3"
	UCI   string `json:"uci,omitempty"`
	Msg   string `json:"msg,omitempty"` // error text
	Color string `json:"color,omitempty"`

	// analyze request (fen in the embedded State; omit it for your current game)
	// and analysis reply (best move in UCI).
	MS    int      `json:"ms,omitempty"`       // time budget, capped at 2000
	Score int      `json:"score_cp,omitempty"` // for the side to move
	Mate  int      `json:"mate,omitempty"`     // >0 mates in n, <0 mated in n
	Depth int      `json:"depth,omitempty"`
	PV    []string `json:"pv,omitempty"`

	// accounts: register/login request, account/rating replies, history,
	// game and leaderboard queries and replies.
	Name     string       `json:"name,omitempty"`
	Password string       `json:"password,omitempty"`
	Rated    bool         `json:"rated,omitempty"`
	Rating   float64      `json:"rating,omitempty"`
	GameID   string       `json:"game_id,omitempty"`
	Page     int          `json:"page,omitempty"`
	Games    []GameInfo   `json:"games,omitempty"`
	Players  []PlayerInfo `json:"players,omitempty"`
	PGN      string       `json:"pgn,omitempty"`
	Level    int          `json:"level,omitempty"`   // queue with mode "ai": 1 (beginner) to 5 (full strength)
	MultiPV  int          `json:"multipv,omitempty"` // analyze: how many lines (default 1, at most 8)
	Lines    []LineInfo   `json:"lines,omitempty"`   // analysis with multipv > 1, best first
	White    string       `json:"white,omitempty"`   // game reply: names ("" = guest or AI)
	Black    string       `json:"black,omitempty"`
	Moves    []string     `json:"moves,omitempty"` // game reply: UCI from the start position in fen
	FENs     []string     `json:"fens,omitempty"`  // game reply: the position after each ply, fens[0] = start

	*match.State
}

// GameInfo is one row of a player's game history.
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

// PlayerInfo is one leaderboard row.
type PlayerInfo struct {
	Name   string  `json:"name"`
	Rating float64 `json:"rating"`
	RD     float64 `json:"rd"`
}

type Heartbeat struct {
	Ping    time.Duration // how often the server pings
	Timeout time.Duration // silence (or a stuck write) longer than this drops the peer
}

var DefaultHeartbeat = Heartbeat{Ping: 5 * time.Second, Timeout: 15 * time.Second}

// Peer is one connected client. Recv is closed when the connection ends;
// Closed is closed at the same moment. Use Write rather than Send directly
// unless you know the peer is still open.
type Peer struct {
	Recv   <-chan Msg
	Send   chan<- Msg
	Closed <-chan struct{}
	Close  func() // flush queued messages, then hang up; safe to call more than once
	Addr   string // remote address, for per-client limits
}

// Write queues m, or returns false if the peer has gone.
func (p *Peer) Write(m Msg) bool {
	select {
	case p.Send <- m:
		return true
	case <-p.Closed:
		return false
	}
}

// Wrap starts the reader and writer goroutines for c, speaking JSON lines.
func Wrap(ctx context.Context, c net.Conn, hb Heartbeat) *Peer { return WrapCodec(ctx, c, hb, JSON) }

// WrapCodec is Wrap with a choice of codec.
func WrapCodec(ctx context.Context, c net.Conn, hb Heartbeat, codec Codec) *Peer {
	recv := make(chan Msg, 4)
	send := make(chan Msg, 8)
	closed := make(chan struct{})
	hangup := make(chan struct{})
	var once, hangOnce sync.Once
	shut := func() { once.Do(func() { close(closed); c.Close() }) }
	closeFn := func() { hangOnce.Do(func() { close(hangup) }) }

	go func() { // reader
		defer close(recv)
		defer shut()
		dec := codec.NewDecoder(c)
		var m Msg // reused: one heap Msg per connection instead of one per message
		for {
			c.SetReadDeadline(time.Now().Add(hb.Timeout))
			m = Msg{}
			if err := dec.Decode(&m); err != nil {
				return
			}
			if m.T == "pong" {
				continue // its only job was to reset the read deadline
			}
			select {
			case recv <- m:
			case <-closed:
				return
			}
		}
	}()

	go func() { // writer
		defer shut()
		ping := time.NewTicker(hb.Ping)
		defer ping.Stop()
		enc := codec.NewEncoder(c)
		cur := new(Msg) // reused so passing it to Encode doesn't allocate per message
		write := func(m Msg) bool {
			c.SetWriteDeadline(time.Now().Add(hb.Timeout))
			*cur = m
			return enc.Encode(cur) == nil
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-closed:
				return
			case <-hangup:
				for { // flush what was queued before Close
					select {
					case m := <-send:
						if !write(m) {
							return
						}
					default:
						return
					}
				}
			case m := <-send:
				if !write(m) {
					return
				}
			case <-ping.C:
				if !write(Msg{T: "ping"}) {
					return
				}
			}
		}
	}()

	return &Peer{Recv: recv, Send: send, Closed: closed, Close: closeFn, Addr: c.RemoteAddr().String()}
}

// Serve accepts connections until ctx ends, running handle for each in its
// own goroutine. Connections from a trusted proxy must start with a PROXY v2
// header naming the real client (see proxy.go); nil trusts nobody.
func Serve(ctx context.Context, ln net.Listener, hb Heartbeat, trustedProxies []netip.Prefix, handle func(*Peer)) error {
	go func() { <-ctx.Done(); ln.Close() }()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go func() {
			addr, err := proxyAddr(c, trustedProxies)
			if err != nil {
				c.Close()
				return
			}
			p := Wrap(ctx, c, hb)
			p.Addr = addr
			handle(p)
		}()
	}
}
