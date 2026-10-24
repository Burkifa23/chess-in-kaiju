package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/fxamacker/cbor/v2"

	"chessinkaiju/internal/network"
)

type wsClient struct {
	t     *testing.T
	c     *websocket.Conn
	cbor  bool
	color string
}

func wsConnect(t *testing.T, url string, useCBOR bool) *wsClient {
	proto := "chess.json"
	if useCBOR {
		proto = "chess.cbor"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{Subprotocols: []string{proto}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return &wsClient{t: t, c: c, cbor: useCBOR}
}

func (w *wsClient) send(m network.Msg) {
	typ, b := websocket.MessageText, []byte(nil)
	if w.cbor {
		typ = websocket.MessageBinary
		b, _ = cbor.Marshal(m)
	} else {
		b, _ = json.Marshal(m)
		b = append(b, '\n')
	}
	if err := w.c.Write(context.Background(), typ, b); err != nil {
		w.t.Fatal(err)
	}
}

func (w *wsClient) recv() network.Msg {
	w.t.Helper()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, b, err := w.c.Read(ctx)
		cancel()
		if err != nil {
			w.t.Fatalf("recv: %v", err)
		}
		var m network.Msg
		if w.cbor {
			err = cbor.Unmarshal(b, &m)
		} else {
			err = json.Unmarshal(bytes.TrimSpace(b), &m)
		}
		if err != nil {
			w.t.Fatalf("decode %x: %v", b, err)
		}
		if m.T == "ping" {
			w.send(network.Msg{T: "pong"})
			continue
		}
		return m
	}
}

func (w *wsClient) expect(typ string) network.Msg {
	w.t.Helper()
	m := w.recv()
	if m.T != typ {
		w.t.Fatalf("got %q (%+v), want %q", m.T, m, typ)
	}
	return m
}

func TestScholarsMateOverWebSocket(t *testing.T) {
	for _, useCBOR := range []bool{false, true} {
		name := map[bool]string{false: "json", true: "cbor"}[useCBOR]
		t.Run(name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s := New(Config{})
			go network.ServeWS(ctx, ln, network.Heartbeat{Ping: 50 * time.Millisecond, Timeout: 2 * time.Second}, nil, nil,
				func(p *network.Peer) { s.HandlePeer(ctx, p) })
			url := "ws://" + ln.Addr().String() + "/ws"

			a, b := wsConnect(t, url, useCBOR), wsConnect(t, url, useCBOR)
			for _, c := range []*wsClient{a, b} {
				c.send(network.Msg{T: "hello"})
				c.expect("welcome")
				c.send(network.Msg{T: "queue", Mode: "pvp", TC: "5+0"})
			}
			a.expect("queued")
			for _, c := range []*wsClient{a, b} {
				c.color = c.expect("start").Color
				c.expect("state")
			}
			white, black := a, b
			if a.color != "white" {
				white, black = b, a
			}
			var last network.Msg
			for i, mv := range []string{"e2e4", "e7e5", "f1c4", "b8c6", "d1h5", "g8f6", "h5f7"} {
				mover := white
				if i%2 == 1 {
					mover = black
				}
				mover.send(network.Msg{T: "move", UCI: mv})
				white.expect("state")
				last = black.expect("state")
			}
			if last.Status != "checkmate" || last.Result != "1-0" {
				t.Fatalf("status=%q result=%q", last.Status, last.Result)
			}
		})
	}
}
