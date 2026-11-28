package main

// Same-Wi-Fi play. The host's game answers "who is hosting?" broadcasts on
// UDP lanPort; a joiner asks every second and lists who answered. Only the
// joiner broadcasts and the reply comes back to the socket that asked, so
// only the host needs a firewall rule, which Windows offers when the host's
// server starts listening on the network.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"time"
)

const (
	lanPort = 7779
	lanAsk  = "chess-kaiju?"
)

// LANHost is one game found on the network.
type LANHost struct {
	Name string // the host's computer name
	Addr string // its game server, host:port
	TC   string // the time control it waits with: the joiner must match it
}

type lanReply struct {
	Name string `json:"name"`
	Port int    `json:"port"`
	TC   string `json:"tc"`
}

// AnswerLAN replies to discovery broadcasts on lanPort until ctx ends.
func AnswerLAN(ctx context.Context, name string, gamePort int, tc func() string) error {
	return answerLAN(ctx, fmt.Sprintf(":%d", lanPort), name, gamePort, tc)
}

func answerLAN(ctx context.Context, listen, name string, gamePort int, tc func() string) error {
	pc, err := net.ListenPacket("udp4", listen)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { pc.Close() })
	defer stop()
	buf := make([]byte, 64)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if string(buf[:n]) != lanAsk {
			continue
		}
		b, _ := json.Marshal(lanReply{Name: name, Port: gamePort, TC: tc()})
		pc.WriteTo(b, from)
	}
}

// FindLAN asks the network every second and calls found for each answer
// (repeats included) until ctx ends.
func FindLAN(ctx context.Context, found func(LANHost)) error {
	return findLAN(ctx, func() []*net.UDPAddr { return broadcastAddrs(lanPort) }, found)
}

func findLAN(ctx context.Context, dsts func() []*net.UDPAddr, found func(LANHost)) error {
	pc, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { pc.Close() })
	defer stop()
	go func() {
		for {
			for _, d := range dsts() {
				pc.WriteTo([]byte(lanAsk), d)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}()
	buf := make([]byte, 512)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		var r lanReply
		ua, ok := from.(*net.UDPAddr)
		if json.Unmarshal(buf[:n], &r) != nil || !ok || r.Port == 0 {
			continue
		}
		found(LANHost{Name: r.Name, TC: r.TC, Addr: net.JoinHostPort(ua.IP.String(), fmt.Sprint(r.Port))})
	}
}

// broadcastAddrs is the global broadcast address plus each network's own:
// Windows sends 255.255.255.255 out of one adapter only.
func broadcastAddrs(port int) []*net.UDPAddr {
	out := []*net.UDPAddr{{IP: net.IPv4bcast, Port: port}}
	for _, ipn := range lanNets() {
		ip := ipn.IP.To4()
		b := make(net.IP, 4)
		for i := range b {
			b[i] = ip[i] | ^ipn.Mask[i]
		}
		out = append(out, &net.UDPAddr{IP: b, Port: port})
	}
	return out
}

// LANAddrs are this computer's network addresses, to show the host.
func LANAddrs() []string {
	var out []string
	for _, ipn := range lanNets() {
		out = append(out, ipn.IP.String())
	}
	return out
}

// lanNets are the IPv4 networks of the adapters that are up and can broadcast.
func lanNets() []*net.IPNet {
	var out []*net.IPNet
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagBroadcast == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && len(ipn.Mask) == 4 {
				out = append(out, ipn)
			}
		}
	}
	return out
}

// JoinAddr turns what a player typed into host:port, adding the game port.
func JoinAddr(s string) string {
	if _, _, err := net.SplitHostPort(s); err == nil {
		return s
	}
	return net.JoinHostPort(s, "7777")
}
