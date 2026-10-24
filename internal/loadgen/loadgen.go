// Package loadgen drives a server with random-move players and measures the
// round trip of every move. The 5,000-room load test and cmd/loadclient
// (the cross-region latency check) both use it.
package loadgen

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"math/rand/v2"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"chessinkaiju/internal/network"
)

// Stats is shared by all players of one run.
type Stats struct {
	Moves, Started atomic.Int64
	mu             sync.Mutex
	lat            []time.Duration
}

// Drain returns and clears the move round trips collected so far.
func (s *Stats) Drain() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.lat
	s.lat = nil
	return out
}

func (s *Stats) add(d time.Duration) {
	s.mu.Lock()
	s.lat = append(s.lat, d)
	s.mu.Unlock()
}

// Dial connects, retrying with backoff: a burst of dials overflows the
// listen backlog (Windows refuses outright), as a real client would retry.
// A non-nil tlsCfg dials TLS (e.g. through Caddy).
func Dial(addr string, tlsCfg *tls.Config) (net.Conn, error) {
	var c net.Conn
	var err error
	for wait := 10 * time.Millisecond; ; wait *= 2 {
		if tlsCfg != nil {
			c, err = tls.Dial("tcp", addr, tlsCfg)
		} else {
			c, err = net.Dial("tcp", addr)
		}
		if err == nil || wait > 5*time.Second {
			return c, err
		}
		time.Sleep(wait)
	}
}

// Player queues for 10+0 games and plays random legal moves with a think
// time of think..3*think, until ctx ends. It times each move from send to
// the state that confirms it. Errors just end the player.
func Player(ctx context.Context, c net.Conn, seed uint64, st *Stats, think time.Duration) {
	defer c.Close()
	go func() { <-ctx.Done(); c.Close() }()
	rng := rand.New(rand.NewPCG(seed, 7))
	var mu sync.Mutex // guards the encoder (moves go out from timer goroutines) and the pending move
	enc := json.NewEncoder(c)
	send := func(m network.Msg) error { mu.Lock(); defer mu.Unlock(); return enc.Encode(m) }
	var pending string
	var sentAt time.Time
	r := bufio.NewReader(c)
	send(network.Msg{T: "hello"})
	send(network.Msg{T: "queue", Mode: "pvp", TC: "10+0"})
	turn := -1
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var m network.Msg
		if json.Unmarshal(line, &m) != nil {
			return
		}
		switch m.T {
		case "ping":
			send(network.Msg{T: "pong"})
		case "start":
			st.Started.Add(1)
			turn = 0
			if m.Color == "black" {
				turn = 1
			}
		case "state":
			mu.Lock()
			if pending != "" && m.Last == pending {
				st.add(time.Since(sentAt))
				pending = ""
			}
			mu.Unlock()
			if m.Status != "playing" { // game over: queue again
				send(network.Msg{T: "queue", Mode: "pvp", TC: "10+0"})
				continue
			}
			if int(m.Turn) == turn && m.Err == "" && len(m.Legal) > 0 {
				mv := m.Legal[rng.IntN(len(m.Legal))]
				wait := think + time.Duration(rng.Int64N(2*int64(think))) // think..3*think: 0.5-1.5 s at the default
				time.AfterFunc(wait, func() {
					mu.Lock()
					pending, sentAt = mv, time.Now()
					err := enc.Encode(network.Msg{T: "move", UCI: mv})
					mu.Unlock()
					if err == nil {
						st.Moves.Add(1)
					}
				})
			}
		}
	}
}
