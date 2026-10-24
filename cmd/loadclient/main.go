// Command loadclient plays random games against a running server and reports
// the move round trip (p50/p99). Run it from a second region against a
// deployed server to check the PRD's < 50 ms global target.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/coder/websocket"

	"chessinkaiju/internal/loadgen"
)

// dialWS opens a chess.json WebSocket and returns it as a byte stream, which
// the JSON-lines players can use unchanged.
func dialWS(ctx context.Context, url string, insecure bool) (net.Conn, error) {
	hc := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure}}}
	c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{Subprotocols: []string{"chess.json"}, HTTPClient: hc})
	if err != nil {
		return nil, err
	}
	return websocket.NetConn(ctx, c, websocket.MessageText), nil
}

func main() {
	addr := flag.String("addr", "127.0.0.1:7777", "server TCP address (host:port)")
	players := flag.Int("players", 200, "concurrent players (two per game)")
	useTLS := flag.Bool("tls", false, "connect with TLS (e.g. Caddy on :7443)")
	insecure := flag.Bool("insecure", false, "with -tls: skip certificate checks (only for local testing)")
	dur := flag.Duration("duration", time.Minute, "how long to measure")
	think := flag.Duration("think", 500*time.Millisecond, "minimum think time per move")
	ws := flag.String("ws", "", "WebSocket URL instead of TCP, e.g. wss://chess.example.com/ws")
	flag.Parse()

	var cfg *tls.Config
	if *useTLS {
		cfg = &tls.Config{InsecureSkipVerify: *insecure}
	}
	ctx, cancel := context.WithTimeout(context.Background(), *dur)
	defer cancel()
	var st loadgen.Stats
	for i := range *players {
		var c net.Conn
		var err error
		if *ws != "" {
			c, err = dialWS(ctx, *ws, *insecure)
		} else {
			c, err = loadgen.Dial(*addr, cfg)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "dial:", err)
			os.Exit(1)
		}
		go loadgen.Player(ctx, c, uint64(i), &st, *think)
	}
	<-ctx.Done()
	lat := st.Drain()
	if len(lat) == 0 {
		fmt.Fprintln(os.Stderr, "no moves measured")
		os.Exit(1)
	}
	slices.Sort(lat)
	fmt.Printf("%d players, %d moves in %v: p50 %v, p99 %v, max %v\n",
		*players, len(lat), *dur, lat[len(lat)/2], lat[len(lat)*99/100], lat[len(lat)-1])
}
