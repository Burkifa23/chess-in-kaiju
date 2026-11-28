// Package server runs the Chess in Kaiju game server. cmd/kaiju-server wraps
// it with flags; the desktop client runs it in-process for local play. It is
// outside internal/ because the client builds in Kaiju's module, which may not
// import chessinkaiju/internal/... directly.
package server

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"chessinkaiju/internal/accounts"
	"chessinkaiju/internal/app"
	"chessinkaiju/internal/match"
	"chessinkaiju/internal/network"
	"chessinkaiju/internal/plugin"
	"chessinkaiju/internal/store"

	// Compiled-in plugins; enable them by name with Options.Plugins.
	_ "chessinkaiju/internal/plugin/bookonly"
	_ "chessinkaiju/internal/plugin/gamelog"
)

// Options mirror cmd/kaiju-server's flags.
type Options struct {
	Addr      string       // TCP listen address
	Listener  net.Listener // if set, serve this instead of listening on Addr (Run closes it)
	WSAddr    string       // WebSocket listen address; "" disables
	WSOrigins string       // extra browser origins, comma-separated
	AIDepth   int
	DataDir   string // crash-recovery log; "" disables persistence
	Plugins   string
	DB        string // SQLite accounts database; "" = guests only
	Trusted   []netip.Prefix
}

// Run serves until ctx is cancelled or a listener fails, then shuts down
// gracefully: rooms finish, the crash log and database are closed.
func Run(ctx context.Context, o Options) (err error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	addr, wsAddr, wsOrigins, aiDepth, dataDir, plugins, db, trusted := o.Addr, o.WSAddr, o.WSOrigins, o.AIDepth, o.DataDir, o.Plugins, o.DB, o.Trusted

	// Bind the ports before touching the crash log: a second server started
	// by mistake fails here instead of rewriting the log under the first.
	ln := o.Listener
	if ln == nil {
		if ln, err = net.Listen("tcp", addr); err != nil {
			return err
		}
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
