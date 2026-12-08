package netproxy

// A Claude account's container on a Linux host doesn't reach this
// computer's loopback, where Bridge listens: its runs reach the host at
// their docker network's gateway address. BridgeOn stands a bridge there,
// for them (claudectr). An address off loopback is reached by more than
// the containers (another docker network's, a neighbour that routes to
// it), and the SOCKS proxy behind it is the user's, often on this
// computer, where it would carry a tunnel to this computer's loopback
// (magpie's gateway, which takes a call from there without a key). So a
// bridge here takes only a tunnel, to port 443 of a host that is no
// loopback, link-local or private address, asked with the bridge's own
// key.

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// listenAt is where a bridge for host listens; a test sees what is asked.
var listenAt = func(host string) (net.Listener, error) { return net.Listen("tcp", net.JoinHostPort(host, "0")) }

// bridgeUser is the user a bridge's key is asked under.
const bridgeUser = "u"

// BridgeOn is a bridge to the SOCKS5 proxy socks listening on host, one of
// this computer's own addresses (a docker network's gateway), not
// loopback: one for each proxy and address, kept while magpie runs. Its
// address carries its key (http://u:<key>@host:port), which every tunnel
// is asked for. An unspecified address, which would serve every network,
// is refused.
func BridgeOn(socks *url.URL, host string) (string, error) {
	ip := net.ParseIP(host)
	if ip == nil || ip.IsUnspecified() {
		return "", fmt.Errorf("a SOCKS bridge listens on one address of this computer's, not %q", host)
	}
	key := socks.String() + "\x00" + ip.String()
	bridgesMu.Lock()
	defer bridgesMu.Unlock()
	if a, ok := bridges[key]; ok {
		return a, nil
	}
	var k [16]byte
	if _, err := rand.Read(k[:]); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(k[:])
	ln, err := listenAt(ip.String())
	if err != nil {
		return "", err
	}
	for tries := 0; carriesToItself(ln.Addr(), socks); tries++ {
		held := ln
		if tries == 3 {
			held.Close()
			return "", fmt.Errorf("no port on %s apart from the SOCKS proxy's %s", host, socks.Host)
		}
		ln, err = listenAt(ip.String())
		held.Close()
		if err != nil {
			return "", err
		}
	}
	s := *socks
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go guardedConn(c, &s, secret)
		}
	}()
	a := (&url.URL{Scheme: "http", User: url.UserPassword(bridgeUser, secret), Host: ln.Addr().String()}).String()
	bridges[key] = a
	return a, nil
}

// guardedConn serves one client of a BridgeOn bridge: its first request
// is read and judged (bridgeRefusal), and one it takes is handed to
// bridgeConn as it came.
func guardedConn(c net.Conn, socks *url.URL, secret string) {
	br := bufio.NewReader(c)
	_ = c.SetReadDeadline(time.Now().Add(time.Minute))
	req, err := http.ReadRequest(br)
	if err != nil {
		c.Close()
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	if code, why := bridgeRefusal(req, secret); code != 0 {
		extra := ""
		if code == http.StatusProxyAuthRequired {
			extra = "Proxy-Authenticate: Basic realm=\"proxy\"\r\n"
		}
		fmt.Fprintf(c, "HTTP/1.1 %d %s\r\n%sContent-Type: text/plain\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
			code, http.StatusText(code), extra, len(why), why)
		c.Close()
		return
	}
	head := "CONNECT " + req.Host + " HTTP/1.1\r\nHost: " + req.Host + "\r\n\r\n"
	bridgeConn(&replayConn{Conn: c, r: io.MultiReader(strings.NewReader(head), br)}, socks)
}

// bridgeRefusal is why a BridgeOn bridge turns req away, a status and its
// words; 0 when it takes it.
func bridgeRefusal(req *http.Request, secret string) (int, string) {
	user, pass, ok := proxyAuth(req.Header.Get("Proxy-Authorization"))
	if !ok || user != bridgeUser || subtle.ConstantTimeCompare([]byte(pass), []byte(secret)) != 1 {
		return http.StatusProxyAuthRequired, "this bridge needs its key"
	}
	if req.Method != http.MethodConnect {
		return http.StatusForbidden, "this bridge carries tunnels (CONNECT) only"
	}
	host, port, err := net.SplitHostPort(req.Host)
	if err != nil || port != bridgePort {
		return http.StatusForbidden, "this bridge carries tunnels to port 443 only"
	}
	if !bridgeTo(host) {
		return http.StatusForbidden, "this bridge carries no tunnel to this computer or a private network"
	}
	return 0, ""
}

// bridgePort and bridgeTo are where a BridgeOn bridge carries tunnels to;
// vars for a test's own server.
var (
	bridgePort = "443"
	bridgeTo   = publicHost
)

// publicHost is whether host may be reached through a BridgeOn bridge: a
// name that is none of this computer's own, or an address that is no
// loopback, link-local, private or unspecified one. A name is passed on
// as it is, for the proxy to resolve (socks5h).
func publicHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	if ip := net.ParseIP(h); ip != nil {
		return !(ip.IsLoopback() || ip.IsUnspecified() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
			ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() || ip.IsMulticast())
	}
	switch {
	case h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost"),
		h == "host.docker.internal" || h == "gateway.docker.internal" || strings.HasSuffix(h, ".internal"):
		return false
	}
	// a number that isn't dotted (2130706433, 0x7f000001) is an address
	// to some resolvers
	return strings.ContainsAny(h, "abcdefghijklmnopqrstuvwxyz") && !strings.HasPrefix(h, "0x")
}

// proxyAuth is a Proxy-Authorization's Basic user and password.
func proxyAuth(v string) (string, string, bool) {
	enc, ok := strings.CutPrefix(v, "Basic ")
	if !ok {
		return "", "", false
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(enc))
	if err != nil {
		return "", "", false
	}
	u, p, ok := strings.Cut(string(b), ":")
	return u, p, ok
}

// replayConn is a connection whose reads come from r first: the request
// a guard read, then the rest.
type replayConn struct {
	net.Conn
	r io.Reader
}

func (c *replayConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (c *replayConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

// EnvForBunOn is EnvForBunWith for a CLI that reaches this computer at
// host only (a docker network's gateway address): a SOCKS proxy is bridged
// there (BridgeOn), not on loopback.
func EnvForBunOn(choice string, env []string, host string) ([]string, error) {
	pinned, err := pinPublic(choice)
	if err != nil {
		return nil, err
	}
	env = EnvWith(pinned, env)
	out := make([]string, 0, len(env))
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		switch strings.ToUpper(k) {
		case "HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY":
			u, err := Parse(v)
			if strings.TrimSpace(v) == "" || err != nil || !IsSOCKS(u) {
				break
			}
			a, err := BridgeOn(u, host)
			if err != nil {
				return nil, fmt.Errorf("the proxy %s is SOCKS, which Claude Code can't use (UnsupportedProxyProtocol), and magpie's HTTP bridge to it on %s didn't start (%v): set an http:// proxy for it instead", Redact(v), host, err)
			}
			e = k + "=" + a
		}
		out = append(out, e)
	}
	return out, nil
}
