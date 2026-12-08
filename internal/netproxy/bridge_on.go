package netproxy

// A Claude account's container on a Linux host is on a docker network of
// its own with no way out (internal): its runs reach the host at the
// network's gateway address alone. BridgeOn stands magpie's proxy there,
// for them (claudectr), the one way their requests leave: straight out,
// or through the user's own proxy (SOCKS or http). An address off loopback
// is reached by more than the containers (another docker network's, a
// neighbour that routes to it), and the proxy behind it is the user's,
// often on this computer, where it would carry a tunnel to this
// computer's loopback (magpie's gateway, which takes a call from there
// without a key). So a bridge here takes only a tunnel, to port 443 of a
// host that is no loopback, link-local or private address, asked with the
// bridge's own key; straight out, a name is taken to the addresses it
// resolves to only when every one is public.

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/netguard"
)

// listenAt is where a bridge for host listens; a test sees what is asked.
var listenAt = func(host string) (net.Listener, error) { return net.Listen("tcp", net.JoinHostPort(host, "0")) }

// bridgeUser is the user a bridge's key is asked under.
const bridgeUser = "u"

// BridgeOn is a bridge listening on host, one of this computer's own
// addresses (a docker network's gateway), that carries what it takes
// through up: the SOCKS5 or http(s) proxy up, or straight out when up is
// nil. One for each proxy and address, kept while magpie runs. Its address
// carries its key (http://u:<key>@host:port), which every tunnel is asked
// for. An unspecified address, which would serve every network, is
// refused.
func BridgeOn(up *url.URL, host string) (string, error) { return BridgeIn(up, host, "", nil) }

// BridgeIn is BridgeOn listening on host in another network namespace,
// ns (a rootless docker's, RootlessKit's own), by listen; "" and nil are
// this computer's own. Its tunnels are dialled from here.
func BridgeIn(up *url.URL, host, ns string, listen func(host string) (net.Listener, error)) (string, error) {
	ip := net.ParseIP(host)
	if ip == nil || ip.IsUnspecified() {
		return "", fmt.Errorf("a bridge listens on one address of this computer's, not %q", host)
	}
	if listen == nil {
		listen = listenAt
	}
	key := "direct\x00" + ip.String() + "\x00" + ns
	if up != nil {
		key = up.String() + "\x00" + ip.String() + "\x00" + ns
	}
	bridgesMu.Lock()
	a, ok := bridges[key]
	bridgesMu.Unlock()
	if ok {
		return a, nil
	}
	// made with the lock let go: a listener in another namespace is made
	// by a helper (seconds), and Bridge's callers share the lock
	var k [16]byte
	if _, err := rand.Read(k[:]); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(k[:])
	ln, err := listen(ip.String())
	if err != nil {
		return "", err
	}
	for tries := 0; up != nil && carriesToItself(ln.Addr(), up); tries++ {
		held := ln
		if tries == 3 {
			held.Close()
			return "", fmt.Errorf("no port on %s apart from the proxy's %s", host, up.Host)
		}
		ln, err = listen(ip.String())
		held.Close()
		if err != nil {
			return "", err
		}
	}
	bridgesMu.Lock()
	defer bridgesMu.Unlock()
	if a, ok := bridges[key]; ok {
		// another call made it meanwhile
		ln.Close()
		return a, nil
	}
	dial := bridgeDialer(up)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go guardedConn(c, dial, secret)
		}
	}()
	a = (&url.URL{Scheme: "http", User: url.UserPassword(bridgeUser, secret), Host: ln.Addr().String()}).String()
	bridges[key] = a
	return a, nil
}

// bridgeDialer is how a BridgeOn bridge reaches a tunnel's host:port:
// through the SOCKS or http(s) proxy up, or, with none, straight to the
// addresses the host resolves to when every one is public (dialPublic),
// so a name pointed at this computer or the owner's network reaches
// nothing.
func bridgeDialer(up *url.URL) func(ctx context.Context, addr string) (net.Conn, error) {
	switch {
	case up == nil:
		return func(ctx context.Context, addr string) (net.Conn, error) {
			return dialPublic(ctx, (&net.Dialer{Timeout: 15 * time.Second}).DialContext, "tcp", addr)
		}
	case IsSOCKS(up):
		u := *up
		return func(ctx context.Context, addr string) (net.Conn, error) { return DialSOCKS(ctx, &u, addr) }
	}
	u := *up
	return func(ctx context.Context, addr string) (net.Conn, error) { return dialConnect(ctx, &u, addr) }
}

// dialConnect connects to addr through the http:// or https:// proxy u,
// with a CONNECT asked with the user and password u's address holds.
func dialConnect(ctx context.Context, u *url.URL, addr string) (net.Conn, error) {
	proxy := proxyAddr(u)
	fail := func(err error) error { return fmt.Errorf("proxyconnect tcp %s->%s: %w", proxy, addr, err) }
	dial := (&net.Dialer{Timeout: 15 * time.Second}).DialContext
	var c net.Conn
	var err error
	if heldPublic(ctx, u.String()) {
		c, err = dialPublic(ctx, dial, "tcp", proxy)
	} else {
		c, err = dial(ctx, "tcp", proxy)
	}
	if err != nil {
		return nil, fail(err)
	}
	if d, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(d)
	} else {
		_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	}
	if u.Scheme == "https" {
		tc := tls.Client(c, &tls.Config{ServerName: u.Hostname()})
		if err := tc.HandshakeContext(ctx); err != nil {
			c.Close()
			return nil, fail(err)
		}
		c = tc
	}
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: addr}, Host: addr, Header: http.Header{}}
	if u.User != nil {
		pw, _ := u.User.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+pw)))
	}
	if err := req.Write(c); err != nil {
		c.Close()
		return nil, fail(err)
	}
	br := bufio.NewReader(c)
	res, err := http.ReadResponse(br, req)
	if err != nil {
		c.Close()
		return nil, fail(err)
	}
	if res.StatusCode != http.StatusOK {
		c.Close()
		return nil, fail(errors.New(strings.TrimSpace(res.Status)))
	}
	_ = c.SetDeadline(time.Time{})
	return &replayConn{Conn: c, r: br}, nil
}

// guardedConn serves one client of a BridgeOn bridge: its first request
// is read and judged (bridgeRefusal), and a tunnel it takes is made with
// dial and carried.
func guardedConn(c net.Conn, dial func(ctx context.Context, addr string) (net.Conn, error), secret string) {
	defer c.Close()
	var ended atomic.Bool
	br := bufio.NewReader(lingerReader{c, &ended})
	_ = c.SetReadDeadline(time.Now().Add(time.Minute))
	req, err := http.ReadRequest(br)
	if err != nil {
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
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	up, err := dial(ctx, req.Host)
	cancel()
	if err != nil {
		refuse(c, err)
		return
	}
	tunnel(c, br, up, &ended)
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

// publicHost is whether host may be reached through a BridgeOn bridge: an
// address that is public (netguard.Public: not loopback, private,
// link-local, CGNAT, 198.18.0.0/15, multicast, nor a mapped or NAT64 form
// of one), or a name that is none of this computer's own nor one a search
// domain or mDNS answers (a single label), nor an address as the C
// library reads one (2130706433, 0x7f.1, 127.1). A name is passed on as
// it is, for the proxy to resolve (socks5h); straight out it is resolved
// and dialled at public addresses only (dialPublic).
func publicHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Zone() == "" && netguard.Public(a)
	}
	switch {
	case h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost"),
		h == "host.docker.internal" || h == "gateway.docker.internal" || strings.HasSuffix(h, ".internal"),
		strings.Contains(h, "%") || !strings.Contains(h, ".") || numericName(h):
		return false
	}
	return true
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

// EnvForBunOn is env for a CLI that reaches this computer at host only (a
// docker network's gateway address, on a network with no way out): its
// only proxy is a BridgeOn bridge there, carrying through the proxy choice
// (or env's) names, or straight out with none. Every *_PROXY variable it
// had is gone; HTTPS_PROXY, HTTP_PROXY and ALL_PROXY name the bridge.
func EnvForBunOn(choice string, env []string, host string) ([]string, error) {
	return EnvForBunIn(choice, env, host, "", nil)
}

// EnvForBunIn is EnvForBunOn with the bridge listening on host in network
// namespace ns, by listen (BridgeIn).
func EnvForBunIn(choice string, env []string, host, ns string, listen func(host string) (net.Listener, error)) ([]string, error) {
	pinned, err := pinPublic(choice)
	if err != nil {
		return nil, err
	}
	env = EnvWith(pinned, env)
	var up *url.URL
	if v := envProxy(env); v != "" {
		u, err := Parse(v)
		if err != nil {
			return nil, fmt.Errorf("the proxy %s: %w", Redact(v), err)
		}
		switch u.Scheme {
		case "http", "https", "socks5", "socks5h":
		default:
			return nil, fmt.Errorf("the proxy %s is none magpie can carry to (http, https or socks5)", Redact(v))
		}
		up = u
	}
	a, err := BridgeIn(up, host, ns, listen)
	if err != nil {
		return nil, fmt.Errorf("magpie's proxy on %s, the only way out of the containers' network, didn't start: %w", host, err)
	}
	out := make([]string, 0, len(env)+3)
	for _, e := range env {
		if k, _, _ := strings.Cut(e, "="); !proxyVar(k) {
			out = append(out, e)
		}
	}
	return append(out, "HTTPS_PROXY="+a, "HTTP_PROXY="+a, "ALL_PROXY="+a), nil
}
