package claudectr

import (
	"errors"
	"net"
	"strings"

	"github.com/yetone/magpie/internal/netproxy"
)

// Proxied is env told the proxy choice names (netproxy.EnvForBunWith) as
// a container's Claude Code reaches it. On a Linux host (linux) a SOCKS
// proxy's HTTP bridge listens on bridgeAt, the containers' network's
// gateway address and one of this computer's; with none ("": rootless
// docker's networks are in RootlessKit's namespace) a SOCKS proxy is an
// error. Elsewhere the bridge is on loopback, which Docker Desktop's
// containers reach. A proxy on loopback is named host.docker.internal
// (ProxyEnv).
func Proxied(choice string, env []string, linux bool, bridgeAt string) ([]string, error) {
	var out []string
	var err error
	if linux && bridgeAt != "" {
		out, err = netproxy.EnvForBunOn(choice, env, bridgeAt)
	} else {
		out, err = netproxy.EnvForBunWith(choice, env, !linux)
		if err != nil && strings.Contains(err.Error(), "SOCKS") {
			return nil, errors.New("the proxy for Claude is SOCKS, which Claude Code can't use, and magpie's HTTP bridge to it is on this computer's loopback, which an account's container doesn't reach: set an http:// proxy for it instead")
		}
	}
	if err != nil {
		return nil, err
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
