package app

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"chessinkaiju/internal/loadgen"
	"chessinkaiju/internal/network"
	"chessinkaiju/internal/store"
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

	// As deployed: every move also goes through the crash-recovery log.
	log, _, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	s := New(Config{Observer: log})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go network.Serve(ctx, ln, network.DefaultHeartbeat, nil, func(p *network.Peer) { s.HandlePeer(ctx, p) })

	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestManyRooms$")
	child.Env = append(os.Environ(), "LOAD_CLIENT_ADDR="+ln.Addr().String(), fmt.Sprintf("LOAD_PLAYERS=%d", 2*rooms))
	child.Stderr = os.Stderr
	out, _ := child.StdoutPipe()
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	// The child prints "moves <total>" and "lat <µs> <µs> ..." (that second's
	// move round trips) once a second; latencies count only inside the window.
	var moves atomic.Int64
	var collecting atomic.Bool
	var latMu sync.Mutex
	var lats []int64
	go func() {
		sc := bufio.NewScanner(out)
		sc.Buffer(nil, 16<<20)
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			switch {
			case len(f) == 2 && f[0] == "moves":
				n, _ := strconv.ParseInt(f[1], 10, 64)
				moves.Store(n)
			case len(f) > 0 && f[0] == "lat" && collecting.Load():
				latMu.Lock()
				for _, v := range f[1:] {
					n, _ := strconv.ParseInt(v, 10, 64)
					lats = append(lats, n)
				}
				latMu.Unlock()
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
	collecting.Store(true)
	b := nextCycle(a.cycles + periods - 1)
	window, m1 := time.Since(start).Round(time.Second), moves.Load()
	collecting.Store(false)
	cancel()
	<-childDone

	latMu.Lock()
	slices.Sort(lats)
	if len(lats) < rooms {
		t.Fatalf("only %d latency samples", len(lats))
	}
	p50, p99 := time.Duration(lats[len(lats)/2])*time.Microsecond, time.Duration(lats[len(lats)*99/100])*time.Microsecond
	latMu.Unlock()
	t.Logf("move round trip over %d samples: p50 %v, p99 %v", len(lats), p50, p99)
	if p99 > 10*time.Millisecond {
		t.Errorf("p99 move round trip %v, PRD limit is 10ms locally", p99)
	}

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
	var st loadgen.Stats
	for i := range players {
		c, err := loadgen.Dial(addr, nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, "dial:", err)
			os.Exit(1)
		}
		go loadgen.Player(context.Background(), c, uint64(i), &st, 500*time.Millisecond)
	}
	for range time.Tick(time.Second) { // the parent kills us when done
		fmt.Println("moves", st.Moves.Load())
		var us []string
		for _, d := range st.Drain() {
			us = append(us, strconv.FormatInt(d.Microseconds(), 10))
		}
		fmt.Println("lat", strings.Join(us, " "))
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
