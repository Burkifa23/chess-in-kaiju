// Command kaiju-server runs the Chess in Kaiju game server.
package main

import (
	"context"
	"flag"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"runtime/debug"

	"chessinkaiju/internal/app"
	"chessinkaiju/internal/network"
)

func main() {
	addr := flag.String("addr", ":7777", "TCP listen address")
	aiDepth := flag.Int("ai-depth", 6, "maximum AI search depth (time limits still apply)")
	gogc := flag.Int("gogc", app.DefaultGCPercent, "GC target percentage (Go's GOGC); see app.DefaultGCPercent")
	flag.Parse()
	debug.SetGCPercent(*gogc)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		slog.Error("listen", "err", err)
		os.Exit(1)
	}
	slog.Info("kaiju-server listening", "addr", ln.Addr().String())

	srv := app.New(app.Config{AIDepth: *aiDepth})
	// ponytail: crash-recovery persistence and the plugin runtime are not built yet (milestone 2).
	if err := network.Serve(ctx, ln, network.DefaultHeartbeat, func(p *network.Peer) { srv.HandlePeer(ctx, p) }); err != nil {
		slog.Error("serve", "err", err)
		os.Exit(1)
	}
	slog.Info("shut down")
}
