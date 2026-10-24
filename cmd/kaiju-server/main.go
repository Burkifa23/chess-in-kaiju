// Command kaiju-server runs the Chess in Kaiju game server.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"

	"chessinkaiju/internal/accounts"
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
	db := flag.String("db", "data/chess.db", `accounts, ratings and game history (SQLite); "" = guests only`)
	backup := flag.String("backup", "", "write a consistent copy of the -db database to this new file, then exit (safe while a server runs)")
	proxies := flag.String("trusted-proxies", "", "CIDRs of reverse proxies whose PROXY headers / X-Forwarded-For are believed, comma-separated (e.g. 172.16.0.0/12)")
	flag.Parse()
	debug.SetGCPercent(*gogc)

	if *backup != "" {
		st, err := accounts.Open(*db)
		if err == nil {
			err = st.Backup(*backup)
			st.Close()
		}
		if err != nil {
			slog.Error("backup", "err", err)
			os.Exit(1)
		}
		slog.Info("backup written", "file", *backup)
		return
	}
	var trusted []netip.Prefix
	for _, c := range strings.Split(*proxies, ",") {
		if c = strings.TrimSpace(c); c != "" {
			p, err := netip.ParsePrefix(c)
			if err != nil {
				slog.Error("bad -trusted-proxies", "cidr", c, "err", err)
				os.Exit(2)
			}
			trusted = append(trusted, p)
		}
	}
	if err := run(*addr, *wsAddr, *wsOrigins, *aiDepth, *dataDir, *plugins, *db, trusted); err != nil {
		slog.Error("kaiju-server", "err", err)
		os.Exit(1)
	}
	slog.Info("shut down")
}

func run(addr, wsAddr, wsOrigins string, aiDepth int, dataDir, plugins, db string, trusted []netip.Prefix) (err error) {
	// SIGTERM is what docker stop and systemd send: shut down as gracefully as Ctrl+C.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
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
	if db != "" {
		if err := os.MkdirAll(filepath.Dir(db), 0o700); err != nil {
			return err
		}
		st, err := accounts.Open(db)
		if err != nil {
			return err
		}
		defer st.Close() // after the log: rooms finishing during shutdown are recorded first
		cfg.Accounts = st
		slog.Info("accounts enabled", "db", db)
	}
	srv := app.New(cfg)
	go srv.Matchmake(ctx)
	n := srv.Restore(ctx, games)
	slog.Info("restored games", "count", n, "of", len(games), "data-dir", dataDir)

	handle := func(p *network.Peer) { srv.HandlePeer(ctx, p) }
	errs := make(chan error, 2)
	slog.Info("kaiju-server listening", "addr", ln.Addr().String())
	go func() { errs <- network.Serve(ctx, ln, network.DefaultHeartbeat, trusted, handle) }()
	listeners := 1
	if wln != nil {
		var origins []string
		for _, o := range strings.Split(wsOrigins, ",") {
			if o = strings.TrimSpace(o); o != "" {
				origins = append(origins, o)
			}
		}
		slog.Info("websocket listening", "addr", "ws://"+wln.Addr().String()+"/ws")
		go func() { errs <- network.ServeWS(ctx, wln, network.DefaultHeartbeat, origins, trusted, handle) }()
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
