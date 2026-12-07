package gateway

// A saved Claude account's runs in a container of its own (claudectr,
// docs/subsystems/claude-containers.md). Everything the bridge does
// differently for them is here; the bridge's files only call in, each
// line marked "flyingfish: claudectr" (TestCtrHooksPresent).

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yetone/magpie/internal/claudectr"
	"github.com/yetone/magpie/internal/egress"
	"github.com/yetone/magpie/internal/netproxy"
	"github.com/yetone/magpie/internal/proc"
)

// ctrTarget is the container a claudeCLI runs in, nil for this machine.
type ctrTarget = claudectr.Target

// ctrFor is the container of the account whose config directory is
// configDir, running and answering, its MCP callback listener up; nil
// when the account runs on this machine. A var for tests.
var ctrFor = func(configDir string) (*ctrTarget, error) {
	if configDir == "" {
		return nil, nil
	}
	c, err := claudectr.Load()
	if err != nil {
		return nil, err
	}
	work, _ := claudeWorkDir()
	t, err := claudectr.NewTarget(c, configDir, work, Version)
	if err != nil || t == nil {
		return t, err
	}
	if err := t.Ensure(context.Background()); err != nil {
		return nil, err
	}
	if t.Callback, err = ctrCallback(c.Callback, t.Gateway); err != nil {
		return nil, err
	}
	return t, nil
}

// claudeBinaryIn is the Claude Code a run in configDir goes to: the
// account's container's when it has one, else claudeBinary's. A container
// that can't be made or doesn't answer is the run's error; the run never
// goes to this machine's Claude Code instead.
func claudeBinaryIn(configDir string) (claudeCLI, error) {
	t, err := ctrFor(configDir)
	if err != nil {
		return claudeCLI{}, err
	}
	if t == nil {
		return claudeBinary()
	}
	return claudeCLI{path: t.Claude, ctr: t}, nil
}

// ctrShim is the shim's executable, magpie's own when ""; a var for tests.
var ctrShim = ""

// ctrCommand runs name with args in the container, through the shim
// (claude-ctr-exec): the root of the run's tree on this machine.
func (c claudeCLI) ctrCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	exe := ctrShim
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			exe = os.Args[0]
		}
	}
	cmd := proc.CommandContext(ctx, exe, append([]string{claudectr.ExecCommand, "--", name}, args...)...)
	// a one-off's context ending (its caller gone) stops the run as an
	// abort does: the shim passes the SIGTERM in, where a SIGKILL of the
	// shim alone left the run going until its lease went stale
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	return cmd
}

// ctrEnv is env with the shim told the container; the shim passes on into
// it what Claude Code's run reads, and nothing of this machine's.
func (c claudeCLI) ctrEnv(env []string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(e string) bool { return strings.HasPrefix(e, claudectr.ShimEnv+"=") })
	return append(env, c.ctr.ShimEnvValue())
}

// ctrProxied is proxied for a run in a container: the proxy on this
// computer's loopback named by host.docker.internal, which the container
// reaches it by. A SOCKS proxy's bridge listens on loopback, which a Linux
// host's containers don't reach.
func (c claudeCLI) ctrProxied(ctx context.Context, env []string) ([]string, error) {
	choice := claudeProxy(ctx)
	if err := egress.Hold(ctx, choice); err != nil {
		return nil, err
	}
	out, err := netproxy.EnvForBunWith(choice, env, runtime.GOOS != "linux")
	if err != nil {
		if strings.Contains(err.Error(), "SOCKS") {
			return nil, errors.New("the proxy for Claude is SOCKS, which Claude Code can't use, and magpie's HTTP bridge to it is on this computer's loopback, which an account's container doesn't reach: set an http:// proxy for it instead")
		}
		return nil, err
	}
	return ctrProxyEnv(out), nil
}

// ctrProxyEnv is env's proxies as a container reaches them: a loopback
// address is host.docker.internal, and that name never goes through one.
func ctrProxyEnv(env []string) []string {
	out := make([]string, 0, len(env)+1)
	noProxy := false
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		switch strings.ToUpper(k) {
		case "HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY":
			e = k + "=" + ctrHostAddr(v)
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

// ctrHostAddr is URL v with a loopback host named host.docker.internal.
func ctrHostAddr(v string) string {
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

// callbackBase is where a run's MCP helper hands a tool call back: the
// containers' listener for a run in one, else the gateway.
func (c claudeCLI) callbackBase() string {
	if c.ctr != nil {
		return c.ctr.Callback
	}
	return callbackBaseURL()
}

// tempRoot is where a run's folder is made: the account's own run folder,
// mounted in its container alone, for one in a container ("" is the temp
// folder).
func (c claudeCLI) tempRoot() string {
	if c.ctr != nil {
		return c.ctr.RunRoot
	}
	return ""
}

// inCtr is where Claude Code sees host path p: in the container for one
// there, else p. Claude Code names a session's project by the folder it
// runs in, and keys a trusted folder by it.
func (c claudeCLI) inCtr(p string) string {
	if c.ctr != nil {
		return c.ctr.Map(p)
	}
	return p
}

// ctrListeners are the callback listeners up, the URL each is reached by
// from a container, by the address it binds.
var ctrListeners struct {
	sync.Mutex
	m   map[string]string
	srv map[string]*http.Server
}

// ctrCallback is the base URL a container's run calls back on: a listener
// of its own that serves the MCP callback path alone, never the gateway,
// which takes a call from the containers' network as a remote one. It
// binds bind ("" or "auto": the containers' network's gateway address,
// gw, on Linux; loopback elsewhere), never every address.
func ctrCallback(bind, gw string) (string, error) {
	auto := bind == "" || bind == "auto"
	if auto {
		host := "127.0.0.1"
		if runtime.GOOS == "linux" {
			if gw == "" || !ctrLocalAddr(gw) {
				// rootless docker's networks are in RootlessKit's own
				// namespace, a remote daemon's on another computer
				return "", fmt.Errorf("the containers' network gateway %q is no address of this computer's (rootless or remote docker), so their tool calls can't reach magpie there: set \"callback\" to an address of this computer's the containers reach, host:port, in claude-containers.json", gw)
			}
			host = gw
		}
		bind = net.JoinHostPort(host, "0")
	}
	host, _, err := net.SplitHostPort(bind)
	if err != nil {
		return "", fmt.Errorf("claude-containers.json's callback %q: %w", bind, err)
	}
	if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
		return "", fmt.Errorf("claude-containers.json's callback %q is not one address of this computer's", bind)
	}
	key := bind
	if auto {
		key = "auto " + bind
	}
	ctrListeners.Lock()
	defer ctrListeners.Unlock()
	if u, ok := ctrListeners.m[key]; ok {
		return u, nil
	}
	ln, err := net.Listen("tcp", bind)
	if err != nil {
		return "", fmt.Errorf("the containers' callback listener: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+claudeMCPPath+"{token}", ctrMCPCall)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	// the containers reach the network's gateway as host.docker.internal
	// (--add-host); an address the file names, by itself
	u := "http://host.docker.internal:" + port
	if !auto {
		u = "http://" + net.JoinHostPort(host, port)
	}
	if ctrListeners.m == nil {
		ctrListeners.m, ctrListeners.srv = map[string]string{}, map[string]*http.Server{}
	}
	ctrListeners.m[key], ctrListeners.srv[key] = u, srv
	return u, nil
}

// ctrLocalAddr is whether ip is one of this computer's own addresses.
var ctrLocalAddr = func(ip string) bool {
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

// ctrMCPCall is a container's run's tool call: answered by the bridge
// whose run the token is, as the gateway's own path would; any other is
// refused, with no other route of the gateway's behind it.
func ctrMCPCall(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	var owner *subscriptionBridge
	bridges.Range(func(k, _ any) bool {
		b := k.(*subscriptionBridge)
		b.mu.Lock()
		_, ok := b.runs[token]
		b.mu.Unlock()
		if ok {
			owner = b
		}
		return !ok
	})
	if owner == nil || token == "" {
		http.Error(w, "unknown or expired Claude run", http.StatusNotFound)
		return
	}
	owner.mcpCall(w, r)
}
