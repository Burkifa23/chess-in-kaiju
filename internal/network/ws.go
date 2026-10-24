package network

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/coder/websocket"
)

// ServeWS serves the same protocol over WebSocket at /ws until ctx ends.
// Clients pick the encoding by subprotocol: "chess.json" (text frames, one
// JSON object each, newline optional; the default) or "chess.cbor" (binary
// frames, CBOR).
//
// origins lists extra hosts allowed to connect from a browser
// (websocket.AcceptOptions.OriginPatterns); same-host and non-browser
// clients are always allowed.
// trustedProxies may set X-Forwarded-For (see proxy.go); nil trusts nobody.
func ServeWS(ctx context.Context, ln net.Listener, hb Heartbeat, origins []string, trustedProxies []netip.Prefix, handle func(*Peer)) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols:   []string{"chess.json", "chess.cbor"},
			OriginPatterns: origins,
		})
		if err != nil {
			return // Accept already wrote the HTTP error
		}
		c.SetReadLimit(maxLine)
		codec, typ := JSONStream, websocket.MessageText
		if c.Subprotocol() == "chess.cbor" {
			codec, typ = CBOR, websocket.MessageBinary
		}
		// NetConn makes the socket a byte stream, so the TCP machinery
		// (heartbeat, deadlines, codecs) is reused unchanged.
		p := WrapCodec(ctx, websocket.NetConn(ctx, c, typ), hb, codec)
		p.Addr = forwardedAddr(r, trustedProxies)
		handle(p)
		<-p.Closed
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
