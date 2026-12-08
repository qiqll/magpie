package netproxy

// A Claude account's container on a Linux host doesn't reach this
// computer's loopback, where Bridge listens: its runs reach the host at
// their docker network's gateway address. BridgeOn stands the same bridge
// there, for them (claudectr).

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// listenAt is where a bridge for host listens; a test sees what is asked.
var listenAt = func(host string) (net.Listener, error) { return net.Listen("tcp", net.JoinHostPort(host, "0")) }

// BridgeOn is Bridge listening on host, one of this computer's own
// addresses (a docker network's gateway), not loopback: one for each
// proxy and address, kept while magpie runs. An unspecified address, which
// would serve every network, is refused.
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
			go bridgeConn(c, &s)
		}
	}()
	a := "http://" + ln.Addr().String()
	bridges[key] = a
	return a, nil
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
