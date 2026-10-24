package network

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var fast = Heartbeat{Ping: 20 * time.Millisecond, Timeout: 80 * time.Millisecond}

func pipe(t *testing.T, hb Heartbeat) (*Peer, net.Conn) {
	srv, cli := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); cli.Close() })
	return Wrap(ctx, srv, hb), cli
}

func TestMessagesBothWays(t *testing.T) {
	p, cli := pipe(t, Heartbeat{Ping: time.Hour, Timeout: time.Hour})
	go cli.Write([]byte(`{"t":"move","uci":"e2e4"}` + "\n"))
	select {
	case m := <-p.Recv:
		if m.T != "move" || m.UCI != "e2e4" {
			t.Fatalf("got %+v", m)
		}
	case <-time.After(time.Second):
		t.Fatal("no message")
	}

	p.Send <- Msg{T: "welcome", Token: "abc"}
	line, err := bufio.NewReader(cli).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	var m Msg
	if err := json.Unmarshal([]byte(line), &m); err != nil || m.T != "welcome" || m.Token != "abc" {
		t.Fatalf("line %q: %v", line, err)
	}
}

func TestSilentPeerIsDropped(t *testing.T) {
	p, cli := pipe(t, fast)
	var pings atomic.Int32
	go func() {
		r := bufio.NewReader(cli)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if strings.Contains(line, `"ping"`) {
				pings.Add(1)
			}
		}
	}()
	select {
	case <-p.Closed:
	case <-time.After(time.Second):
		t.Fatal("silent peer never dropped")
	}
	if pings.Load() == 0 {
		t.Fatal("no pings sent before drop")
	}
}

func TestPongKeepsPeerAlive(t *testing.T) {
	p, cli := pipe(t, fast)
	go func() {
		r := bufio.NewReader(cli)
		for {
			if _, err := r.ReadString('\n'); err != nil {
				return
			}
			cli.Write([]byte(`{"t":"pong"}` + "\n"))
		}
	}()
	select {
	case <-p.Closed:
		t.Fatal("peer answering pings was dropped")
	case <-time.After(300 * time.Millisecond):
	}
}

func TestBadInputClosesConnection(t *testing.T) {
	for name, input := range map[string]string{
		"malformed": "{not json\n",
		"huge":      `{"t":"move","uci":"` + strings.Repeat("x", 100_000) + `"}` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			p, cli := pipe(t, Heartbeat{Ping: time.Hour, Timeout: time.Hour})
			go cli.Write([]byte(input))
			go func() { // drain anything the server writes
				buf := make([]byte, 1024)
				for {
					if _, err := cli.Read(buf); err != nil {
						return
					}
				}
			}()
			select {
			case <-p.Closed:
			case <-time.After(time.Second):
				t.Fatal("connection stayed open")
			}
		})
	}
}

func TestServeAcceptsConnections(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan Msg, 1)
	done := make(chan struct{})
	go func() {
		Serve(ctx, ln, Heartbeat{Ping: time.Hour, Timeout: time.Hour}, nil, func(p *Peer) { got <- <-p.Recv })
		close(done)
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c.Write([]byte(`{"t":"hello"}` + "\n"))
	select {
	case m := <-got:
		if m.T != "hello" {
			t.Fatalf("got %+v", m)
		}
	case <-time.After(time.Second):
		t.Fatal("handler never got the message")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Serve did not return after cancel")
	}
}

func TestCloseEndsPeer(t *testing.T) {
	p, cli := pipe(t, Heartbeat{Ping: time.Hour, Timeout: time.Hour})
	p.Close()
	select {
	case <-p.Closed:
	case <-time.After(time.Second):
		t.Fatal("Close did not close")
	}
	cli.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := cli.Read(make([]byte, 1)); err == nil {
		t.Fatal("client side still open")
	}
}
