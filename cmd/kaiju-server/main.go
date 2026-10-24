// Command kaiju-server runs the Chess in Kaiju game server.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"

	"chessinkaiju/internal/app"
	"chessinkaiju/internal/match"
	"chessinkaiju/internal/network"
	"chessinkaiju/internal/plugin"
	"chessinkaiju/internal/store"

	// Compiled-in plugins; enable them by name with -plugins.
	_ "chessinkaiju/internal/plugin/bookonly"
	_ "chessinkaiju/internal/plugin/gamelog"
)

func main() {
	addr := flag.String("addr", ":7777", "TCP listen address")
	aiDepth := flag.Int("ai-depth", 6, "maximum AI search depth (time limits still apply)")
	gogc := flag.Int("gogc", app.DefaultGCPercent, "GC target percentage (Go's GOGC); see app.DefaultGCPercent")
	dataDir := flag.String("data-dir", "data", `directory for the crash-recovery log; "" disables persistence`)
	plugins := flag.String("plugins", "", "plugins to enable, e.g. gamelog:./pgn,bookonly:book.txt")
	wsAddr := flag.String("ws-addr", ":7778", `WebSocket listen address (path /ws); "" disables`)
	wsOrigins := flag.String("ws-origins", "", "extra browser origins allowed on WebSocket, comma-separated hosts")
	flag.Parse()
	debug.SetGCPercent(*gogc)

	if err := run(*addr, *wsAddr, *wsOrigins, *aiDepth, *dataDir, *plugins); err != nil {
		slog.Error("kaiju-server", "err", err)
		os.Exit(1)
	}
	slog.Info("shut down")
}

func run(addr, wsAddr, wsOrigins string, aiDepth int, dataDir, plugins string) (err error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	// Bind the ports before touching the crash log: a second server started
	// by mistake fails here instead of rewriting the log under the first.
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer ln.Close()
	var wln net.Listener
	if wsAddr != "" {
		if wln, err = net.Listen("tcp", wsAddr); err != nil {
			return err
		}
		defer wln.Close()
	}

	var observers []match.Observer
	pl, err := plugin.Build(plugins) // plugins first: their vetoes run before anything is logged
	if err != nil {
		return err
	}
	if pl != nil {
		observers = append(observers, pl)
	}
	var games []store.Game
	if dataDir != "" {
		log, recovered, err := store.Open(dataDir)
		if err != nil {
			return err
		}
		defer func() { // runs after srv.Wait below: every room has stopped writing
			if cerr := log.Close(); cerr != nil {
				slog.Error("crash log close", "err", cerr)
				err = errors.Join(err, cerr)
			}
		}()
		observers = append(observers, log)
		games = recovered
	}

	cfg := app.Config{AIDepth: aiDepth}
	if len(observers) > 0 {
		cfg.Observer = match.Multi(observers...)
	}
	srv := app.New(cfg)
	n := srv.Restore(ctx, games)
	slog.Info("restored games", "count", n, "of", len(games), "data-dir", dataDir)

	handle := func(p *network.Peer) { srv.HandlePeer(ctx, p) }
	errs := make(chan error, 2)
	slog.Info("kaiju-server listening", "addr", ln.Addr().String())
	go func() { errs <- network.Serve(ctx, ln, network.DefaultHeartbeat, handle) }()
	listeners := 1
	if wln != nil {
		var origins []string
		for _, o := range strings.Split(wsOrigins, ",") {
			if o = strings.TrimSpace(o); o != "" {
				origins = append(origins, o)
			}
		}
		slog.Info("websocket listening", "addr", "ws://"+wln.Addr().String()+"/ws")
		go func() { errs <- network.ServeWS(ctx, wln, network.DefaultHeartbeat, origins, handle) }()
		listeners++
	}
	err = <-errs // the first listener to stop (Ctrl+C or failure) stops the rest
	stop()
	for range listeners - 1 {
		err = errors.Join(err, <-errs)
	}
	srv.Wait()
	return err
}
