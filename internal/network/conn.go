// Package network moves messages between the server and clients:
// newline-delimited JSON over TCP, with a ping/pong heartbeat.
//
// ponytail: JSON lines over plain TCP. Add WebSocket when a browser client
// exists, and CBOR if JSON ever shows up in a profile.
package network

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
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
	*match.State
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

// Wrap starts the reader and writer goroutines for c.
func Wrap(ctx context.Context, c net.Conn, hb Heartbeat) *Peer {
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
		sc := bufio.NewScanner(c)
		sc.Buffer(make([]byte, 512), maxLine)
		var m Msg // reused: one heap Msg per connection instead of one per line
		for {
			c.SetReadDeadline(time.Now().Add(hb.Timeout))
			if !sc.Scan() {
				return
			}
			m = Msg{}
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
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
		enc := json.NewEncoder(c) // Encode appends the '\n'
		cur := new(Msg)           // reused so passing it to Encode doesn't allocate per message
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

	return &Peer{Recv: recv, Send: send, Closed: closed, Close: closeFn}
}

// Serve accepts connections until ctx ends, running handle for each in its own goroutine.
func Serve(ctx context.Context, ln net.Listener, hb Heartbeat, handle func(*Peer)) error {
	go func() { <-ctx.Done(); ln.Close() }()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go handle(Wrap(ctx, c, hb))
	}
}
