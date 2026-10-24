package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Login rotates the session token: the client must keep the new one.
func TestClientSavesRotatedTokenFromAccount(t *testing.T) {
	hellos := make(chan string, 4)
	addr := fakeServer(t, func(c net.Conn, r *bufio.Reader) {
		tok := readMsg(r).Token
		hellos <- tok
		if tok != "" { // a known token: welcome it back, as the server does
			c.Write([]byte(`{"t":"welcome","token":"` + tok + `"}` + "\n"))
			return
		}
		c.Write([]byte(`{"t":"welcome","token":"guest"}` + "\n"))
		c.Write([]byte(`{"t":"account","token":"acct","name":"alice","rating":1500}` + "\n"))
		time.Sleep(300 * time.Millisecond)
		c.Close() // force a reconnect
	})
	file := filepath.Join(t.TempDir(), "session.token")
	cl := NewClient(addr)
	cl.TokenFile = file
	cl.backoff = func(int) time.Duration { return 10 * time.Millisecond }
	go cl.Run()
	defer cl.Stop()
	<-hellos
	if tok := <-hellos; tok != "acct" {
		t.Fatalf("reconnected with %q, want the rotated token", tok)
	}
	if b, _ := os.ReadFile(file); string(b) != "acct" {
		t.Fatalf("token file %q", b)
	}
}

// selfSigned makes a throwaway certificate for a local TLS listener.
func selfSigned(t *testing.T) tls.Certificate {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{"localhost"}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func TestClientDialsTLS(t *testing.T) {
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{selfSigned(t)}})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		got <- readMsg(bufio.NewReader(c)).T
		c.Write([]byte(`{"t":"welcome","token":"x"}` + "\n"))
		time.Sleep(time.Second)
	}()
	cl := NewClient(ln.Addr().String())
	cl.TLS = &tls.Config{InsecureSkipVerify: true} // a test certificate; real use verifies
	go cl.Run()
	defer cl.Stop()
	select {
	case tt := <-got:
		if tt != "hello" {
			t.Fatalf("got %q over TLS", tt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no hello over TLS")
	}
}

func TestMenuLevelAndRated(t *testing.T) {
	m := NewMenu("5+3")
	if m.Level != 3 {
		t.Fatalf("default level %d", m.Level)
	}
	m.SetLevel(9)
	m.SetLevel(0)
	if m.Level != 3 {
		t.Fatalf("out-of-range levels changed it to %d", m.Level)
	}
	m.SetLevel(1)
	if m.Level != 1 || LevelName(1) != "Beginner" || LevelName(5) != "Master" {
		t.Fatalf("level %d %q %q", m.Level, LevelName(1), LevelName(5))
	}
}

func TestReplayStepsAndClamps(t *testing.T) {
	r := NewReplay([]string{"f0", "f1", "f2"}, []string{"e2e4", "e7e5"})
	if r.FEN() != "f2" || r.Last() != "e7e5" {
		t.Fatalf("starts at the end: %q %q", r.FEN(), r.Last())
	}
	r.Step(-1)
	if r.FEN() != "f1" || r.Last() != "e2e4" {
		t.Fatalf("%q %q", r.FEN(), r.Last())
	}
	r.Step(-5)
	if r.FEN() != "f0" || r.Last() != "" {
		t.Fatalf("clamped start: %q %q", r.FEN(), r.Last())
	}
	r.Step(9)
	if r.FEN() != "f2" || r.Ply != 2 {
		t.Fatal("clamped end")
	}
	if r.Label() != "move 2 of 2" {
		t.Fatalf("label %q", r.Label())
	}
}

func TestHintTextWithSeveralLines(t *testing.T) {
	m := Msg{UCI: "e2e4", Score: 25, Depth: 9, Lines: []LineInfo{{UCI: "e2e4", Score: 25}, {UCI: "d2d4", Score: 20}, {UCI: "g1f3", Mate: 3}}}
	got := HintText(m)
	for _, want := range []string{"e2e4 (+0.25", "d2d4 (+0.20)", "g1f3 (mate in 3)"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q lacks %q", got, want)
		}
	}
}

func TestScreenOfViews(t *testing.T) {
	cases := []struct {
		view, color, queued string
		over                bool
		want                Screen
	}{
		{"", "", "", false, ScreenMenu},
		{"login", "", "", false, ScreenLogin},
		{"history", "", "", false, ScreenHistory},
		{"replay", "", "", false, ScreenReplay},
		{"login", "white", "", false, ScreenGame}, // a game always wins over menus
		{"", "", "pvp", false, ScreenWaiting},
	}
	for _, c := range cases {
		if got := ScreenOf(c.view, c.color, c.queued, c.over); got != c.want {
			t.Errorf("%+v: got %v", c, got)
		}
	}
}

// Back from a replay returns to the history list; from anything else, to the menu.
func TestBackView(t *testing.T) {
	for view, want := range map[string]string{"replay": "history", "history": "", "login": ""} {
		if got := BackView(view); got != want {
			t.Errorf("%s: got %q want %q", view, got, want)
		}
	}
}

// The real TLS setup verifies the certificate against the host in the address.
func TestTLSConfigVerifiesHost(t *testing.T) {
	cert := selfSigned(t)
	leaf, _ := x509.ParseCertificate(cert.Certificate[0])
	for _, addr := range []string{"localhost:7443", "[::1]:7443"} {
		host, _, _ := net.SplitHostPort(addr)
		if c := TLSConfig(addr, false); c.ServerName != host || c.InsecureSkipVerify {
			t.Errorf("%s: %+v", addr, c)
		}
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.(*tls.Conn).Handshake()
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	c := TLSConfig("localhost:"+port, false)
	if _, err := tls.Dial("tcp", ln.Addr().String(), c); err == nil {
		t.Fatal("an untrusted certificate was accepted")
	}
	c.RootCAs = x509.NewCertPool()
	c.RootCAs.AddCert(leaf)
	conn, err := tls.Dial("tcp", ln.Addr().String(), c)
	if err != nil {
		t.Fatalf("trusted certificate refused: %v", err)
	}
	conn.Close()
	if !TLSConfig("x:1", true).InsecureSkipVerify {
		t.Fatal("insecure flag ignored")
	}
}
