package network

import (
	"bufio"
	"context"
	"encoding/binary"
	"net"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/coder/websocket"
)

var loopback = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}

// proxyV2 builds a PROXY protocol v2 header for a TCP4 connection.
func proxyV2(src, dst netip.AddrPort) []byte {
	h := []byte("\r\n\r\n\x00\r\nQUIT\n")
	h = append(h, 0x21, 0x11) // v2 PROXY, TCP over IPv4
	h = binary.BigEndian.AppendUint16(h, 12)
	s, d := src.Addr().As4(), dst.Addr().As4()
	h = append(h, s[:]...)
	h = append(h, d[:]...)
	h = binary.BigEndian.AppendUint16(h, src.Port())
	return binary.BigEndian.AppendUint16(h, dst.Port())
}

// serveTCP runs Serve with the given trusted proxies and reports each peer's
// address and first message.
func serveTCP(t *testing.T, trusted []netip.Prefix) (string, chan [2]string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	got := make(chan [2]string, 4)
	go Serve(ctx, ln, Heartbeat{Ping: time.Hour, Timeout: time.Hour}, trusted, func(p *Peer) {
		m, ok := <-p.Recv
		if ok {
			got <- [2]string{p.Addr, m.T}
		} else {
			got <- [2]string{p.Addr, "closed"}
		}
	})
	return ln.Addr().String(), got
}

func await(t *testing.T, ch chan [2]string) [2]string {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatal("no peer")
		return [2]string{}
	}
}

func TestProxyHeaderFromTrustedProxyGivesClientAddr(t *testing.T) {
	addr, got := serveTCP(t, loopback)
	c, _ := net.Dial("tcp", addr)
	defer c.Close()
	c.Write(proxyV2(netip.MustParseAddrPort("203.0.113.7:5555"), netip.MustParseAddrPort("10.0.0.2:7777")))
	c.Write([]byte(`{"t":"hello"}` + "\n"))
	if v := await(t, got); v != [2]string{"203.0.113.7:5555", "hello"} {
		t.Fatalf("got %v", v)
	}
}

func TestTrustedProxyMustSendHeader(t *testing.T) {
	addr, got := serveTCP(t, loopback)
	c, _ := net.Dial("tcp", addr)
	defer c.Close()
	c.Write([]byte(`{"t":"hello","x":"y"}` + "\n")) // no PROXY header: hung up on, never handled
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || isTimeout(err) {
		t.Fatalf("connection without a PROXY header stayed open: %v", err)
	}
	select {
	case v := <-got:
		t.Fatalf("handler ran for %v", v)
	default:
	}
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

func TestUntrustedPeerCannotClaimAnAddress(t *testing.T) {
	addr, got := serveTCP(t, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")})
	c, _ := net.Dial("tcp", addr)
	defer c.Close()
	bufio.NewWriter(c)
	c.Write([]byte(`{"t":"hello"}` + "\n"))
	if v := await(t, got); v[1] != "hello" || netip.MustParseAddrPort(v[0]).Addr() != netip.MustParseAddr("127.0.0.1") {
		t.Fatalf("got %v", v)
	}
}

func TestWSForwardedForOnlyFromTrustedProxy(t *testing.T) {
	for _, tc := range []struct {
		trusted []netip.Prefix
		want    string
	}{{loopback, "198.51.100.9"}, {nil, "127.0.0.1"}} {
		ln, _ := net.Listen("tcp", "127.0.0.1:0")
		ctx, cancel := context.WithCancel(context.Background())
		got := make(chan string, 1)
		go ServeWS(ctx, ln, Heartbeat{Ping: time.Hour, Timeout: time.Hour}, nil, tc.trusted, func(p *Peer) { got <- p.Addr })
		dctx, dcancel := context.WithTimeout(context.Background(), 2*time.Second)
		c, _, err := websocket.Dial(dctx, "ws://"+ln.Addr().String()+"/ws", &websocket.DialOptions{
			HTTPHeader: http.Header{"X-Forwarded-For": {"1.2.3.4, 198.51.100.9"}}})
		if err != nil {
			t.Fatal(err)
		}
		addr := <-got
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			host = addr // a forwarded address has no port
		}
		if host != tc.want {
			t.Errorf("trusted=%v: addr %q, want %q", tc.trusted, host, tc.want)
		}
		c.CloseNow()
		dcancel()
		cancel()
	}
}
