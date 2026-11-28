// Command kaiju-server runs the Chess in Kaiju game server.
package main

import (
	"context"
	"flag"
	"log/slog"
	"net/netip"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"

	"chessinkaiju/internal/accounts"
	"chessinkaiju/internal/app"
	"chessinkaiju/server"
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
	// SIGTERM is what docker stop and systemd send: shut down as gracefully as Ctrl+C.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := server.Run(ctx, server.Options{
		Addr: *addr, WSAddr: *wsAddr, WSOrigins: *wsOrigins, AIDepth: *aiDepth,
		DataDir: *dataDir, Plugins: *plugins, DB: *db, Trusted: trusted,
	})
	if err != nil {
		slog.Error("kaiju-server", "err", err)
		os.Exit(1)
	}
	slog.Info("shut down")
}
