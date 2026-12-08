package netproxy

import (
	"bufio"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// A bridge for a Linux host's containers listens on the address they reach
// this computer at (their network's gateway), not loopback, and is a
// bridge Bridged knows; an address that would serve every network is
// refused. (claudectr, T-306.)
func TestCtrBridgeOnListensWhereContainersReach(t *testing.T) {
	var asked []string
	was := listenAt
	listenAt = func(host string) (net.Listener, error) {
		asked = append(asked, host)
		return net.Listen("tcp", "127.0.0.1:0")
	}
	t.Cleanup(func() { listenAt = was })
	env, err := EnvForBunOn("", []string{"ALL_PROXY=socks5://198.51.100.7:1080", "PATH=/bin"}, "172.30.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != "172.30.0.1" {
		t.Fatalf("listened on %q, not the gateway", asked)
	}
	var got string
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "ALL_PROXY="); ok {
			got = v
		}
	}
	u, err := url.Parse(got)
	if err != nil || u.Scheme != "http" || u.User == nil || !strings.HasPrefix(u.Host, "127.0.0.1:") || !Bridged(got) {
		t.Fatalf("ALL_PROXY %q", got)
	}
	if p, _ := u.User.Password(); len(p) < 32 {
		t.Fatalf("the bridge's key %q", p)
	}
	again, err := EnvForBunOn("", []string{"ALL_PROXY=socks5://198.51.100.7:1080"}, "172.30.0.1")
	if err != nil || len(asked) != 1 || again[0] != "ALL_PROXY="+got {
		t.Fatalf("a second bridge: %v %v %q", again, err, asked)
	}
	socks, _ := url.Parse("socks5://198.51.100.7:1080")
	for _, bad := range []string{"0.0.0.0", "::", "", "gateway"} {
		if _, err := BridgeOn(socks, bad); err == nil {
			t.Errorf("a bridge on %q", bad)
		}
	}
	if env, err := EnvForBunOn("", []string{"HTTPS_PROXY=http://10.0.0.1:3128"}, "172.30.0.1"); err != nil || env[0] != "HTTPS_PROXY=http://10.0.0.1:3128" {
		t.Fatalf("an http proxy: %v %v", env, err)
	}
}

// askBridge sends one request to the bridge at a, as a client would, and is the
// status of its answer.
func askBridge(t *testing.T, a, method, target, auth string) int {
	t.Helper()
	u, _ := url.Parse(a)
	c, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	req := method + " " + target + " HTTP/1.1\r\nHost: " + strings.TrimPrefix(target, "http://") + "\r\n"
	if auth != "" {
		req += "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(auth)) + "\r\n"
	}
	if _, err := c.Write([]byte(req + "\r\n")); err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	res.Body.Close()
	return res.StatusCode
}

// A bridge off loopback is reached by more than the containers, and the
// SOCKS proxy behind it is the user's, often on this computer: it takes
// only its key's tunnels to port 443 of a public host, never one to this
// computer's loopback (magpie's gateway takes a call from there without a
// key) or a private network, nor a plain request.
func TestCtrBridgeOnTakesOnlyItsKeysTunnelsOut(t *testing.T) {
	was := listenAt
	listenAt = func(string) (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }
	t.Cleanup(func() { listenAt = was })
	// a SOCKS proxy that is down: a tunnel taken gets the bridge's 502
	dead, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := dead.Addr().String()
	dead.Close()
	socks, _ := url.Parse("socks5://" + addr)
	a, err := BridgeOn(socks, "172.30.0.9")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(a)
	key, _ := u.User.Password()
	good := bridgeUser + ":" + key
	for _, c := range []struct {
		method, target, auth string
		want                 int
	}{
		{"CONNECT", "api.anthropic.com:443", "", http.StatusProxyAuthRequired},
		{"CONNECT", "api.anthropic.com:443", bridgeUser + ":wrong", http.StatusProxyAuthRequired},
		{"CONNECT", "api.anthropic.com:443", good, http.StatusBadGateway},
		{"CONNECT", "160.79.104.10:443", good, http.StatusBadGateway},
		{"CONNECT", "127.0.0.1:443", good, http.StatusForbidden},
		{"CONNECT", "localhost:443", good, http.StatusForbidden},
		{"CONNECT", "[::1]:443", good, http.StatusForbidden},
		{"CONNECT", "host.docker.internal:443", good, http.StatusForbidden},
		{"CONNECT", "192.168.1.1:443", good, http.StatusForbidden},
		{"CONNECT", "169.254.169.254:443", good, http.StatusForbidden},
		{"CONNECT", "2130706433:443", good, http.StatusForbidden},
		{"CONNECT", "api.anthropic.com:8080", good, http.StatusForbidden},
		{"GET", "http://api.anthropic.com/", good, http.StatusForbidden},
		{"GET", "http://api.anthropic.com:443/", good, http.StatusForbidden},
	} {
		if got := askBridge(t, a, c.method, c.target, c.auth); got != c.want {
			t.Errorf("%s %s (key %v): %d, want %d", c.method, c.target, c.auth == good, got, c.want)
		}
	}
}

// A client given the bridge's address, its key in it as Claude Code is
// given it, has its tunnel carried through the SOCKS proxy whole.
func TestCtrBridgeOnCarriesItsKeysTunnel(t *testing.T) {
	was, wasPort, wasTo := listenAt, bridgePort, bridgeTo
	listenAt = func(string) (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "tls "+r.URL.Path) }))
	defer srv.Close()
	_, bridgePort, _ = net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
	bridgeTo = func(h string) bool { return h == "127.0.0.1" }
	t.Cleanup(func() { listenAt, bridgePort, bridgeTo = was, wasPort, wasTo })
	socks, n := fakeSOCKS(t, "me", "secret")
	a, err := BridgeOn(socks, "172.30.0.10")
	if err != nil {
		t.Fatal(err)
	}
	pu, _ := url.Parse(a)
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(pu)
	res, err := (&http.Client{Transport: tr}).Get(srv.URL + "/b")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(got) != "tls /b" || n.Load() != 1 {
		t.Fatalf("%q, %d carried", got, n.Load())
	}
}
