package network

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// Behind a reverse proxy every connection comes from the proxy, so limits
// keyed on the remote address would lump all players together. A trusted
// proxy tells us the real client: a PROXY protocol v2 header on TCP
// (caddy-l4's `proxy_protocol v2`), X-Forwarded-For on WebSocket (Caddy sets
// it). Only peers inside a trusted prefix are believed; anyone else could
// forge either.

func trusted(addr string, prefixes []netip.Prefix) bool {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return false
	}
	ip := ap.Addr().Unmap()
	for _, p := range prefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

var proxySig = []byte("\r\n\r\n\x00\r\nQUIT\n")

// proxyAddr returns the client address for c: the PROXY v2 source address if
// c comes from a trusted proxy (which must then send the header), otherwise
// c's own remote address.
func proxyAddr(c net.Conn, prefixes []netip.Prefix) (string, error) {
	remote := c.RemoteAddr().String()
	if !trusted(remote, prefixes) {
		return remote, nil
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer c.SetReadDeadline(time.Time{})
	hdr := make([]byte, 16)
	if _, err := io.ReadFull(c, hdr); err != nil {
		return "", err
	}
	if !bytes.Equal(hdr[:12], proxySig) || hdr[12]>>4 != 2 {
		return "", errors.New("network: trusted proxy sent no PROXY v2 header")
	}
	body := make([]byte, binary.BigEndian.Uint16(hdr[14:]))
	if _, err := io.ReadFull(c, body); err != nil {
		return "", err
	}
	if hdr[12]&0x0F == 0 { // LOCAL: the proxy's own health check
		return remote, nil
	}
	switch hdr[13] >> 4 { // address family
	case 1: // IPv4: src(4) dst(4) srcport dstport
		if len(body) >= 12 {
			ip := netip.AddrFrom4([4]byte(body[0:4]))
			return netip.AddrPortFrom(ip, binary.BigEndian.Uint16(body[8:])).String(), nil
		}
	case 2: // IPv6: src(16) dst(16) srcport dstport
		if len(body) >= 36 {
			ip := netip.AddrFrom16([16]byte(body[0:16]))
			return netip.AddrPortFrom(ip, binary.BigEndian.Uint16(body[32:])).String(), nil
		}
	}
	return "", errors.New("network: unsupported PROXY v2 address")
}

// forwardedAddr returns the client address for an HTTP request: the last
// X-Forwarded-For entry (the one our trusted proxy added) if the request
// came from a trusted proxy, otherwise the request's own remote address.
func forwardedAddr(r *http.Request, prefixes []netip.Prefix) string {
	xff := r.Header.Get("X-Forwarded-For")
	if xff == "" || !trusted(r.RemoteAddr, prefixes) {
		return r.RemoteAddr
	}
	parts := strings.Split(xff, ",")
	return strings.TrimSpace(parts[len(parts)-1])
}
