package netproxy

import (
	"net"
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
	if !strings.HasPrefix(got, "http://127.0.0.1:") || !Bridged(got) {
		t.Fatalf("ALL_PROXY %q", got)
	}
	again, err := EnvForBunOn("", []string{"ALL_PROXY=socks5://198.51.100.7:1080"}, "172.30.0.1")
	if err != nil || len(asked) != 1 || again[0] != "ALL_PROXY="+got {
		t.Fatalf("a second bridge: %v %v %q", again, err, asked)
	}
	u, _ := url.Parse("socks5://198.51.100.7:1080")
	for _, bad := range []string{"0.0.0.0", "::", "", "gateway"} {
		if _, err := BridgeOn(u, bad); err == nil {
			t.Errorf("a bridge on %q", bad)
		}
	}
	if env, err := EnvForBunOn("", []string{"HTTPS_PROXY=http://10.0.0.1:3128"}, "172.30.0.1"); err != nil || env[0] != "HTTPS_PROXY=http://10.0.0.1:3128" {
		t.Fatalf("an http proxy: %v %v", env, err)
	}
}
