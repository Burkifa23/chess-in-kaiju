package network

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/fxamacker/cbor/v2"

	"chessinkaiju/internal/match"
)

// echoWS runs ServeWS with a handler that answers every message with
// {t:"echo", uci:<the uci>, state:{fen:<the uci>}} and returns the ws:// URL.
func echoWS(t *testing.T, origins []string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go ServeWS(ctx, ln, Heartbeat{Ping: time.Hour, Timeout: time.Hour}, origins, nil, func(p *Peer) {
		for m := range p.Recv {
			p.Write(Msg{T: "echo", UCI: m.UCI, State: &match.State{FEN: m.UCI, Legal: []string{"a", "b"}}})
		}
	})
	return "ws://" + ln.Addr().String() + "/ws"
}

func dial(t *testing.T, url, proto string, hdr http.Header) (*websocket.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{Subprotocols: []string{proto}, HTTPHeader: hdr})
	if err == nil {
		t.Cleanup(func() { c.CloseNow() })
	}
	return c, err
}

func readTimeout(c *websocket.Conn) (websocket.MessageType, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return c.Read(ctx)
}

func TestWSJSONRoundTrip(t *testing.T) {
	c, err := dial(t, echoWS(t, nil), "chess.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Subprotocol() != "chess.json" {
		t.Fatalf("subprotocol %q", c.Subprotocol())
	}
	c.Write(context.Background(), websocket.MessageText, []byte(`{"t":"move","uci":"e2e4"}`+"\n"))
	typ, b, err := readTimeout(c)
	if err != nil || typ != websocket.MessageText {
		t.Fatalf("type %v err %v", typ, err)
	}
	var m Msg
	if err := json.Unmarshal(b, &m); err != nil || m.T != "echo" || m.UCI != "e2e4" || m.State == nil || m.FEN != "e2e4" {
		t.Fatalf("%s: %v", b, err)
	}
}

func TestWSCBORRoundTrip(t *testing.T) {
	c, err := dial(t, echoWS(t, nil), "chess.cbor", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := cbor.Marshal(Msg{T: "move", UCI: "g1f3"})
	c.Write(context.Background(), websocket.MessageBinary, b)
	typ, b, err := readTimeout(c)
	if err != nil || typ != websocket.MessageBinary {
		t.Fatalf("type %v err %v", typ, err)
	}
	var m Msg
	if err := cbor.Unmarshal(b, &m); err != nil || m.T != "echo" || m.UCI != "g1f3" || m.State == nil || m.FEN != "g1f3" || len(m.Legal) != 2 {
		t.Fatalf("%x: %+v %v", b, m, err)
	}
	// Same field names as JSON, so one protocol document covers both.
	var raw map[string]any
	cbor.Unmarshal(b, &raw)
	if _, ok := raw["fen"]; !ok {
		t.Fatalf("cbor keys %v, want the json names", raw)
	}
}

func TestWSRejectsForeignOrigin(t *testing.T) {
	url := echoWS(t, nil)
	if _, err := dial(t, url, "chess.json", http.Header{"Origin": {"http://evil.example"}}); err == nil {
		t.Fatal("cross-origin browser connection accepted")
	}
	url = echoWS(t, []string{"chess.example.com"})
	if _, err := dial(t, url, "chess.json", http.Header{"Origin": {"https://chess.example.com"}}); err != nil {
		t.Fatalf("allowed origin refused: %v", err)
	}
}

func TestWSBadInputCloses(t *testing.T) {
	for name, tc := range map[string]struct {
		proto string
		typ   websocket.MessageType
		data  []byte
	}{
		"malformed cbor": {"chess.cbor", websocket.MessageBinary, []byte{0xff, 0xff, 0x00}},
		"oversize json":  {"chess.json", websocket.MessageText, append(append([]byte(`{"t":"move","uci":"`), bytes.Repeat([]byte("x"), 100_000)...), `"}`...)},
	} {
		t.Run(name, func(t *testing.T) {
			c, err := dial(t, echoWS(t, nil), tc.proto, nil)
			if err != nil {
				t.Fatal(err)
			}
			c.Write(context.Background(), tc.typ, tc.data)
			if _, _, err := readTimeout(c); err == nil {
				t.Fatal("connection stayed open")
			}
		})
	}
}

func FuzzCBORDecode(f *testing.F) {
	good, _ := cbor.Marshal(Msg{T: "move", UCI: "e2e4", State: &match.State{FEN: "x"}})
	f.Add(good)
	f.Add([]byte{0xa1, 0x61, 0x74})
	f.Fuzz(func(t *testing.T, b []byte) {
		var m Msg
		CBOR.NewDecoder(bytes.NewReader(b)).Decode(&m) // must never panic or hang
	})
}

// Review finding: browsers send one JSON object per frame, with no newline.
func TestWSJSONFramesWithoutNewline(t *testing.T) {
	c, err := dial(t, echoWS(t, nil), "chess.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, uci := range []string{"e2e4", "d2d4"} {
		c.Write(context.Background(), websocket.MessageText, []byte(`{"t":"move","uci":"`+uci+`"}`))
		_, b, err := readTimeout(c)
		var m Msg
		if err != nil || json.Unmarshal(b, &m) != nil || m.UCI != uci {
			t.Fatalf("%s: %q %v", uci, b, err)
		}
	}
}
