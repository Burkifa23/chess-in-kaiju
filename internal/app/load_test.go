package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"chessinkaiju/internal/network"
)

// TestManyRooms checks the PRD scale target: 5,000 concurrent PvP rooms on
// 4 cores with under 5% of busy CPU time spent in garbage collection.
// The 10,000 players run in a child process over real TCP, so only the
// server's own GC is measured.
func TestManyRooms(t *testing.T) {
	if addr := os.Getenv("LOAD_CLIENT_ADDR"); addr != "" {
		runLoadClients(addr)
		return
	}
	if testing.Short() {
		t.Skip("load test; run without -short")
	}
	const rooms = 5000
	const periods = 2 // measure over whole GC cycles; see nextCycle below
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(4))
	defer debug.SetGCPercent(debug.SetGCPercent(DefaultGCPercent)) // as cmd/kaiju-server runs it

	s := New(Config{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go network.Serve(ctx, ln, network.DefaultHeartbeat, func(p *network.Peer) { s.HandlePeer(ctx, p) })

	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestManyRooms$")
	child.Env = append(os.Environ(), "LOAD_CLIENT_ADDR="+ln.Addr().String(), fmt.Sprintf("LOAD_PLAYERS=%d", 2*rooms))
	child.Stderr = os.Stderr
	out, _ := child.StdoutPipe()
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	var moves atomic.Int64 // child prints its running move count once a second
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			if n, err := strconv.ParseInt(strings.TrimPrefix(sc.Text(), "moves "), 10, 64); err == nil {
				moves.Store(n)
			}
		}
	}()

	childDone := make(chan struct{})
	go func() { child.Wait(); close(childDone) }()
	deadline := time.Now().Add(60 * time.Second)
	for s.seated() < 2*rooms {
		select {
		case <-childDone:
			t.Fatalf("client process exited early; %d/%d players seated", s.seated(), 2*rooms)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d/%d players seated", s.seated(), 2*rooms)
		}
		time.Sleep(100 * time.Millisecond)
	}

	// runtime/metrics refreshes its CPU estimates only when a GC cycle ends,
	// so the window must start and stop on cycle boundaries to be exact.
	nextCycle := func(after uint64) cpuStats {
		limit := time.Now().Add(3 * time.Minute)
		for {
			if s := cpuSample(); s.cycles > after {
				return s
			}
			if time.Now().After(limit) {
				t.Fatalf("no GC cycle within 3 minutes; is the load running?")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	a := nextCycle(cpuSample().cycles)
	start, m0 := time.Now(), moves.Load()
	b := nextCycle(a.cycles + periods - 1)
	window, m1 := time.Since(start).Round(time.Second), moves.Load()
	cancel()
	<-childDone

	// Idle mark workers only run on cores that had nothing else to do, so
	// runtime/metrics says to subtract them to get the GC cost actually paid.
	idle := b.gcIdle - a.gcIdle
	paid := b.gc - a.gc - idle
	frac := paid / (paid + b.user - a.user)
	t.Logf("%d rooms, ~%d moves in %v, %d GC cycles: GC = %.2f%% of busy CPU (plus %.2fs of otherwise-idle cores)",
		rooms, m1-m0, window, b.cycles-a.cycles, 100*frac, idle)
	if m1-m0 < rooms {
		t.Fatalf("only %d moves in the window; load did not run", m1-m0)
	}
	if !(frac <= 0.05) { // also fails on NaN
		t.Fatalf("GC used %.2f%% of CPU, PRD limit is 5%%", 100*frac)
	}
}

// seated counts sessions currently in a game.
func (s *Server) seated() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, sess := range s.sessions {
		if sess.room != nil {
			n++
		}
	}
	return n
}

// runLoadClients is the child process: dial all players and print progress.
func runLoadClients(addr string) {
	players, _ := strconv.Atoi(os.Getenv("LOAD_PLAYERS"))
	ctx := context.Background()
	var moves, started atomic.Int64
	for i := range players {
		// A burst of dials overflows the listen backlog (Windows refuses
		// outright), so retry with backoff like a real client would.
		var c net.Conn
		var err error
		for wait := 10 * time.Millisecond; ; wait *= 2 {
			if c, err = net.Dial("tcp", addr); err == nil || wait > 5*time.Second {
				break
			}
			time.Sleep(wait)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "dial:", err)
			os.Exit(1)
		}
		go randomPlayer(ctx, c, uint64(i), &moves, &started)
	}
	for range time.Tick(time.Second) { // the parent kills us when done
		fmt.Println("moves", moves.Load())
	}
}

type cpuStats struct {
	gc, gcIdle, user float64
	cycles           uint64
}

func cpuSample() cpuStats {
	s := []metrics.Sample{
		{Name: "/cpu/classes/gc/total:cpu-seconds"},
		{Name: "/cpu/classes/gc/mark/idle:cpu-seconds"},
		{Name: "/cpu/classes/user:cpu-seconds"},
		{Name: "/gc/cycles/total:gc-cycles"},
	}
	metrics.Read(s)
	return cpuStats{s[0].Value.Float64(), s[1].Value.Float64(), s[2].Value.Float64(), s[3].Value.Uint64()}
}

// randomPlayer queues for a 10+0 game and plays random legal moves with a
// human-like 0.5-1.5 s think time, until ctx ends. Errors just end the player.
func randomPlayer(ctx context.Context, c net.Conn, seed uint64, moves, started *atomic.Int64) {
	defer c.Close()
	go func() { <-ctx.Done(); c.Close() }()
	rng := rand.New(rand.NewPCG(seed, 7))
	enc := json.NewEncoder(c)
	r := bufio.NewReader(c)
	enc.Encode(network.Msg{T: "hello"})
	enc.Encode(network.Msg{T: "queue", Mode: "pvp", TC: "10+0"})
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
			enc.Encode(network.Msg{T: "pong"})
		case "start":
			started.Add(1)
			turn = 0
			if m.Color == "black" {
				turn = 1
			}
		case "state":
			if m.Status != "playing" { // game over: queue again
				enc.Encode(network.Msg{T: "queue", Mode: "pvp", TC: "10+0"})
				continue
			}
			if int(m.Turn) == turn && m.Err == "" && len(m.Legal) > 0 {
				mv := m.Legal[rng.IntN(len(m.Legal))]
				think := 500*time.Millisecond + time.Duration(rng.IntN(1000))*time.Millisecond
				time.AfterFunc(think, func() {
					if enc.Encode(network.Msg{T: "move", UCI: mv}) == nil {
						moves.Add(1)
					}
				})
			}
		}
	}
}
