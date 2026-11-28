package main

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestLANDiscovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0") // grab a free port for the host
	if err != nil {
		t.Fatal(err)
	}
	listen := pc.LocalAddr().String()
	pc.Close()
	go answerLAN(ctx, listen, "frank-pc", 7777, func() string { return "5+3" })

	dst, _ := net.ResolveUDPAddr("udp4", listen)
	got := make(chan LANHost, 1)
	go findLAN(ctx, func() []*net.UDPAddr { return []*net.UDPAddr{dst} }, func(h LANHost) {
		select {
		case got <- h:
		default:
		}
	})
	select {
	case h := <-got:
		if want := (LANHost{Name: "frank-pc", Addr: "127.0.0.1:7777", TC: "5+3"}); h != want {
			t.Fatalf("found %+v, want %+v", h, want)
		}
	case <-ctx.Done():
		t.Fatal("no host found")
	}
}

func TestJoinAddr(t *testing.T) {
	for in, want := range map[string]string{"192.168.1.23": "192.168.1.23:7777", "10.0.0.5:9000": "10.0.0.5:9000"} {
		if got := JoinAddr(in); got != want {
			t.Errorf("JoinAddr(%q) = %q, want %q", in, got, want)
		}
	}
}
