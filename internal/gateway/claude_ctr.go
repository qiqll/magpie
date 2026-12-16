package gateway

// A saved Claude account's runs in a container of its own (claudectr,
// docs/subsystems/claude-containers.md). Everything the bridge does
// differently for them is here; the bridge's files only call in, each
// line marked "flyingfish: claudectr" (TestCtrHooksPresent).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yetone/magpie/internal/claudectr"
	"github.com/yetone/magpie/internal/egress"
	"github.com/yetone/magpie/internal/proc"
	"github.com/yetone/magpie/internal/provider"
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
	if t.Callback, err = ctrCallbackIn(c.Callback, t.Gateway, t.NetNS); err != nil {
		return nil, err
	}
	// the network's fence lets its containers reach the listener, and
	// nothing else of this computer's
	if err := t.OpenCallback(); err != nil {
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

// ctrEnv is env with the shim told the container, and the run's id (so
// the run's pid there is found, ctrRunOf); the shim passes on into it what
// Claude Code's run reads, and nothing of this machine's.
func (c claudeCLI) ctrEnv(env []string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(e string) bool {
		return strings.HasPrefix(e, claudectr.ShimEnv+"=") || strings.HasPrefix(e, claudectr.RunEnv+"=")
	})
	return append(env, c.ctr.ShimEnvValue(), claudectr.RunEnv+"="+randomToken()[:16])
}

// ctrLinux is whether this is a Linux host, whose containers reach it at
// their network's gateway address only; a var for tests.
var ctrLinux = runtime.GOOS == "linux"

// ctrProxied is proxied for a run in a container: its only way out, its
// network being internal, is magpie's proxy (claudectr.Proxied) carrying
// through the proxy for Claude, or straight out. On a Linux host it
// listens on the containers' network's gateway address when that is this
// computer's, or in rootless docker's namespace (with callback auto), else
// on the address claude-containers.json's callback names, which the
// containers reach this computer at.
func (c claudeCLI) ctrProxied(ctx context.Context, env []string) ([]string, error) {
	choice := claudeProxy(ctx)
	if err := egress.Hold(ctx, choice); err != nil {
		return nil, err
	}
	at, gw := "", c.ctr.Gateway
	u, err := url.Parse(c.ctr.Callback)
	auto := err == nil && u.Hostname() == "host.docker.internal"
	if ctrLinux && gw != "" && auto && c.ctr.NetNS.Rootless() {
		// rootless docker's gateway is in RootlessKit's namespace, where
		// the proxy is made, beside the callback listener
		out, err := ctrProxiedIn(choice, env, true, gw, c.ctr.NetNS)
		if err != nil {
			return nil, err
		}
		return out, claudectr.OpenProxy(c.ctr.NetNS, gw, out)
	}
	if ctrLinux && gw != "" && !c.ctr.NetNS.Rootless() && ctrLocalAddr(gw) {
		at = gw
	} else if ctrLinux && err == nil && !auto && ctrLocalAddr(u.Hostname()) {
		at = u.Hostname()
	}
	out, err := claudectr.Proxied(choice, env, ctrLinux, at)
	if err != nil {
		return nil, err
	}
	// let through the fence of the account's network, at its gateway, in
	// the namespace the fence is in (rootless docker's)
	if ctrLinux {
		if err := claudectr.OpenProxy(c.ctr.NetNS, gw, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ctrProxyEnv and ctrHostAddr are claudectr's, a sign-in's container's too.
var (
	ctrProxyEnv = claudectr.ProxyEnv
	ctrHostAddr = claudectr.HostAddr
)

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
func ctrCallback(bind, gw string) (string, error) { return ctrCallbackIn(bind, gw, claudectr.NetNS{}) }

// ctrCallbackIn is ctrCallback for a daemon whose networks are in ns:
// with bind auto and a rootless daemon's namespace, the listener is made
// there, on the gateway address (NetNS.Listen), and served from here.
func ctrCallbackIn(bind, gw string, ns claudectr.NetNS) (string, error) {
	auto := bind == "" || bind == "auto"
	inNS := false
	if auto {
		host := "127.0.0.1"
		switch {
		case ns.Rootless() && gw != "":
			// rootless docker's networks are in RootlessKit's own
			// namespace: the gateway is that namespace's address
			host, inNS = gw, true
		case runtime.GOOS != "linux":
		case gw == "" || !ctrLocalAddr(gw):
			// a remote daemon's are on another computer
			return "", fmt.Errorf("the containers' network gateway %q is no address of this computer's (remote docker), so their tool calls can't reach magpie there: set \"callback\" to an address of this computer's the containers reach, host:port, in claude-containers.json", gw)
		default:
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
		key = "auto " + bind + " " + ns.ID
	}
	ctrListeners.Lock()
	defer ctrListeners.Unlock()
	if u, ok := ctrListeners.m[key]; ok {
		return u, nil
	}
	var ln net.Listener
	if inNS {
		// made by a helper in the namespace (seconds), with the lock let
		// go: every run's ctrFor reads it; port 0, so two can't collide
		ctrListeners.Unlock()
		ln, err = ctrListenIn(ns)(host)
		ctrListeners.Lock()
		if u, ok := ctrListeners.m[key]; ok {
			if ln != nil {
				ln.Close()
			}
			return u, nil
		}
	} else {
		ln, err = net.Listen("tcp", bind)
	}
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

// ctrLocalAddr is whether ip is one of this computer's own addresses; a
// var for tests.
var ctrLocalAddr = claudectr.LocalAddr

// ctrProxiedIn is claudectr's, a var for tests.
var ctrProxiedIn = claudectr.ProxiedIn

// ctrListenIn is how a listener is made in ns; a var for tests.
var ctrListenIn = func(ns claudectr.NetNS) func(string) (net.Listener, error) { return ns.Listen }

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

// ctrMarkTimeout bounds the container's marking of its config folder
// before a run (ctrMarkFor).
var ctrMarkTimeout = 15 * time.Second

// ctrMark has the container of a run mark its account's .claude.json
// (claudectr's MarkConfig); a var for tests.
var ctrMark = func(t *ctrTarget, keys []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), ctrMarkTimeout)
	defer cancel()
	return t.MarkConfig(ctx, keys...)
}

// ctrMarking holds each container's marking, by its name: two writes of
// its .claude.json never at once.
var ctrMarking struct {
	sync.Mutex
	m map[string]*sync.Mutex
}

// ctrMarkFor is, for a run in a container, its account's onboarding and
// keys (the folders it works in, as the container names them) marked in
// the container, never by this machine in the account's folder (T-386:
// that folder is the container's to write, and a link it put there would
// have this machine write what it names). Asked of each run as it starts,
// a docker exec: a mark remembered here would outlive the account's
// folder made again (forgotten and signed in to again). It says whether
// binary runs in a container, the work done there or logged; false,
// nothing was done.
func ctrMarkFor(binary claudeCLI, keys ...string) bool {
	if binary.ctr == nil {
		return false
	}
	name := binary.ctr.Name
	ctrMarking.Lock()
	if ctrMarking.m == nil {
		ctrMarking.m = map[string]*sync.Mutex{}
	}
	mu := ctrMarking.m[name]
	if mu == nil {
		mu = &sync.Mutex{}
		ctrMarking.m[name] = mu
	}
	ctrMarking.Unlock()
	mu.Lock()
	defer mu.Unlock()
	if err := ctrMark(binary.ctr, keys); err != nil {
		log.Printf("claude: %s's onboarding and work folder not marked in its container: %v", name, err)
	}
	return true
}

// ctrDrop has the container of a run remove its session (claudectr's
// DropSession); a var for tests.
var ctrDrop = func(t *ctrTarget, sid string, dirs []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), ctrMarkTimeout)
	defer cancel()
	return t.DropSession(ctx, sid, dirs...)
}

// ctrDropFor is, for a run in a container, its session sid removed from
// the project folders dirs (this machine's names for them) in the
// container (T-386). It says whether binary runs in one.
func ctrDropFor(binary claudeCLI, dirs []string, sid string) bool {
	if binary.ctr == nil {
		return false
	}
	if err := ctrDrop(binary.ctr, sid, dirs); err != nil {
		log.Printf("claude: a one-off run's session not removed in %s: %v", binary.ctr.Name, err)
	}
	return true
}

// removeSessionIn removes session sid from project folder dir when dir is
// in a saved account's config folder, inside that folder alone (os.Root):
// a link the account's container put there, in place of the projects
// folder or of the session, never has this machine remove what it names
// (T-386). Its passing files are in the container's own temp folder, or
// this machine's for an account that runs here (claudeTempDir). It says
// whether dir was such a folder.
func removeSessionIn(dir, sid string) bool {
	folder, rel, ok := provider.ClaudeAccountFolder(dir)
	if !ok {
		return false
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return true
	}
	defer root.Close()
	_ = root.Remove(filepath.Join(rel, sid+".jsonl"))
	_ = root.RemoveAll(filepath.Join(rel, sid))
	if tmp := claudeTempDir(dir); tmp != "" {
		_ = os.RemoveAll(filepath.Join(tmp, sid))
	}
	return true
}

// sessionRead is os.ReadFile of a session's file; in a saved account's
// folder, read inside it and never through a link (T-386): a link its
// container put in place of a session would have this machine copy what
// it names into a session the container reads.
func sessionRead(path string) ([]byte, error) { return provider.ReadClaudeAccountFile(path) }

// sessionStat is os.Stat of a session's file, a saved account's read
// inside its folder, a link refused.
func sessionStat(path string) (os.FileInfo, error) { return provider.StatClaudeAccountFile(path) }

// sessionWrite writes a new session's file, its folder made: in a saved
// account's folder, inside it (provider.WriteClaudeAccountFile), never
// where a link there leads; elsewhere as a file of 0600, removed when the
// write fails.
func sessionWrite(path string, b []byte) error {
	if _, _, ok := provider.ClaudeAccountFolder(path); ok {
		return provider.WriteClaudeAccountFile(path, b)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func init() { provider.ClaudeAuthStatusInCtrVia(ctrAuthStatus) }

// ctrAuthStatus is what `claude auth status --json` printed, stdout and
// stderr as one, in the container of the saved account whose config
// directory is configDir: the Claude Code its runs, warm-ups and model
// tests go to (claudeBinaryIn), through the proxy ctx names (the
// account's, provider.ViaLogin) and never past the user's region hold.
// An account with no container here, or one that can't be made or
// doesn't answer, is an error: it is never asked of this machine's
// Claude Code instead (T-371). It is given wait once its container is up
// and it has its room there (claudeRoomT, as a warm-up takes it). A
// non-zero exit is an *exec.ExitError, out holding what it printed;
// docker's own (125-127) with no JSON printed is an error.
func ctrAuthStatus(ctx context.Context, configDir string, wait time.Duration) ([]byte, error) {
	t, err := ctrFor(configDir)
	if err != nil {
		return nil, fmt.Errorf("its container isn't up: %w", err)
	}
	if t == nil {
		return nil, fmt.Errorf("it has no container here")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	binary := claudeCLI{path: t.Claude, ctr: t}
	tmp, err := os.MkdirTemp(binary.tempRoot(), claudeTempPrefix())
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	// the run's own wait starts once it has its room: the container's
	// making, the proxy and the room are the caller's ctx's
	run, stop := context.WithCancel(ctx)
	defer stop()
	cmd := binary.command(run, "auth", "status", "--json")
	cmd.Dir = tmp
	cmd.Stdin = strings.NewReader("")
	env, err := binary.proxied(ctx, cleanClaudeEnv(os.Environ()))
	if err != nil {
		return nil, err
	}
	cmd.Env = binary.env(env, configDir)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	const what = "a Claude Code auth status at a lapse"
	room, err := roomForCmd(cmd).take(ctx, what)
	if err != nil {
		return nil, fmt.Errorf("no room in its container: %w", err)
	}
	defer room(false)
	timer := time.AfterFunc(wait, stop)
	defer timer.Stop()
	tree, err := proc.StartTree(cmd)
	if err != nil {
		return nil, err
	}
	err = tree.Wait()
	if run.Err() != nil {
		return nil, fmt.Errorf("no answer in %s", wait)
	}
	// docker's own exit codes (the shim's exec failed, its container gone
	// since Ensure) are no answer of Claude Code's
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() >= 125 && exit.ExitCode() <= 127 && !json.Valid([]byte(strings.TrimSpace(out.String()))) {
		return nil, fmt.Errorf("its container's run failed (exit %d): %s", exit.ExitCode(), clip(strings.TrimSpace(out.String())))
	}
	return []byte(out.String()), err
}
