package claudectr

import (
	"errors"
	"net"
	"strings"

	"github.com/yetone/magpie/internal/netproxy"
)

// Proxied is env for a container's Claude Code: its only proxy is
// magpie's (netproxy.EnvForBunOn), carrying through the proxy choice
// names, or straight out with none. The container's network has no way
// out of its own (internal), so magpie's proxy is the one way its
// requests leave. On a Linux host (linux) it listens on at, the network's
// gateway address and one of this computer's; with none ("": a remote
// daemon's) the run is refused.
// Elsewhere it is on loopback, which Docker Desktop's containers reach as
// host.docker.internal (ProxyEnv).
func Proxied(choice string, env []string, linux bool, at string) ([]string, error) {
	return ProxiedIn(choice, env, linux, at, NetNS{})
}

// ProxiedIn is Proxied with magpie's proxy listening on at in ns: a
// rootless daemon's namespace, where its network's gateway is
// (NetNS.Listen), or this computer's own for the zero NetNS.
func ProxiedIn(choice string, env []string, linux bool, at string, ns NetNS) ([]string, error) {
	return ProxiedVia(choice, env, linux, at, ns, at)
}

// ProxiedVia is ProxiedIn for the containers of the network whose gateway
// is gw, whose fence lets them reach the proxy at at (claude-containers.json's
// callback address, when it isn't the gateway).
func ProxiedVia(choice string, env []string, linux bool, at string, ns NetNS, gw string) ([]string, error) {
	host := "127.0.0.1"
	if linux {
		if at == "" {
			return nil, errors.New("an account's container has no way out but magpie's proxy on its network's gateway, which is no address of this computer's here (remote docker): its runs can't reach Anthropic")
		}
		host = at
	}
	var listen func(string) (net.Listener, error)
	if ns.Rootless() {
		listen = ns.Listen
	}
	out, err := netproxy.EnvForBunIn(choice, env, host, ns.ID, listen)
	if err != nil {
		return nil, err
	}
	if linux {
		// the network's fence lets the containers reach it, and nothing
		// else of this computer's (fence.go)
		if err := openProxy(ns, gw, out); err != nil {
			return nil, err
		}
	}
	return ProxyEnv(out), nil
}

// ProxyEnv is env's proxies as a container reaches them: a loopback
// address is host.docker.internal, and that name never goes through one.
func ProxyEnv(env []string) []string {
	out := make([]string, 0, len(env)+1)
	noProxy := false
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		switch strings.ToUpper(k) {
		case "HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY":
			e = k + "=" + HostAddr(v)
		case "NO_PROXY":
			noProxy = true
			if v == "" {
				e = k + "=host.docker.internal"
			} else {
				e = k + "=" + v + ",host.docker.internal"
			}
		}
		out = append(out, e)
	}
	if !noProxy {
		out = append(out, "NO_PROXY=host.docker.internal")
	}
	return out
}

// HostAddr is URL v with a loopback host named host.docker.internal.
func HostAddr(v string) string {
	u, err := netproxy.Parse(v)
	if err != nil || u.Host == "" {
		return v
	}
	switch strings.ToLower(u.Hostname()) {
	case "127.0.0.1", "localhost", "::1":
		if p := u.Port(); p != "" {
			u.Host = net.JoinHostPort("host.docker.internal", p)
		} else {
			u.Host = "host.docker.internal"
		}
		return u.String()
	}
	return v
}

// LocalAddr is whether ip is one of this computer's own addresses.
func LocalAddr(ip string) bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.String() == ip {
			return true
		}
	}
	return false
}
