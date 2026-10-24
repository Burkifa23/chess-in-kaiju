package loadgen

import (
	"context"
	"net"
	"testing"
	"time"

	"chessinkaiju/internal/app"
	"chessinkaiju/internal/network"
)

func TestPlayersPlayAndMeasure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := app.New(app.Config{})
	go network.Serve(ctx, ln, network.DefaultHeartbeat, nil, func(p *network.Peer) { s.HandlePeer(ctx, p) })

	var st Stats
	for i := range 2 {
		c, err := Dial(ln.Addr().String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		go Player(ctx, c, uint64(i), &st, 50*time.Millisecond)
	}
	deadline := time.Now().Add(5 * time.Second)
	for st.Moves.Load() < 6 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if st.Started.Load() != 2 || st.Moves.Load() < 6 {
		t.Fatalf("started %d, moves %d", st.Started.Load(), st.Moves.Load())
	}
	if lat := st.Drain(); len(lat) < 4 {
		t.Fatalf("%d latency samples", len(lat))
	}
}
