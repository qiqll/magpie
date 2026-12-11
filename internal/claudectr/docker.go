package claudectr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/proc"
)

// HostOK is whether this machine runs accounts' containers: a Linux host
// only. Docker Desktop (a Mac's, Windows') hands a container's connection
// to host.docker.internal to the host as from 127.0.0.1, so a container
// reaches every loopback service, magpie's gateway without a key among
// them (T-304 spike, 3); there it waits for a network of the containers'
// own (T-312). A var for tests.
var HostOK = runtime.GOOS == "linux"

// command is the docker CLI's command, reaching the daemon through a
// guard (guard.go) alone: d's own when it has one, else one that makes no
// container (DOCKER_HOST is the guard's; the file's context or host say
// which daemon the guard is in front of).
func (d Docker) command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	if d.Via == "" {
		var err error
		if d, err = d.guarded(policy{}); err != nil {
			return nil, err
		}
	}
	name := d.CLI
	if name == "" {
		name = "docker"
	}
	cmd := proc.CommandContext(ctx, name, args...)
	cmd.Env = append(dropDockerEnv(os.Environ()), "DOCKER_HOST=unix://"+d.Via)
	return cmd, nil
}

// withEnv gives cmd, a docker CLI's command, env, keeping the guard it
// reaches the daemon through.
func withEnv(cmd *exec.Cmd, env []string) {
	host := ""
	for _, e := range cmd.Env {
		if strings.HasPrefix(e, "DOCKER_HOST=") {
			host = e
		}
	}
	cmd.Env = append(dropDockerEnv(env), host)
}

// dropDockerEnv is env without what would point the docker CLI at a
// daemon of its own.
func dropDockerEnv(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		switch k {
		case "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH", "DOCKER_TLS":
			continue
		}
		out = append(out, e)
	}
	return out
}

// rawCommand is the docker CLI's command straight to the daemon, with the
// file's context or host: `magpie claude-ctr image build` alone, the
// user's own build.
func (d Docker) rawCommand(ctx context.Context, args ...string) *exec.Cmd {
	name := d.CLI
	if name == "" {
		name = "docker"
	}
	var pre []string
	if d.Context != "" {
		pre = append(pre, "--context", d.Context)
	}
	if d.Host != "" {
		pre = append(pre, "-H", d.Host)
	}
	return proc.CommandContext(ctx, name, append(pre, args...)...)
}

// out runs the CLI, its output trimmed; its error says what it printed.
func (d Docker) out(ctx context.Context, args ...string) (string, error) {
	cmd, err := d.command(ctx, args...)
	if err != nil {
		return "", err
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return strings.TrimSpace(stdout.String()), fmt.Errorf("docker %s: %s", args[0], clip(msg))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func clip(s string) string {
	if len(s) > 400 {
		return s[:400] + "…"
	}
	return s
}

// healthyFor is how long a container that answered is taken to be up
// without asking again.
const healthyFor = 60 * time.Second

var ensuring sync.Map // a *sync.Mutex by container

var healthy struct {
	sync.Mutex
	until map[string]time.Time // by container and spec
	gw    map[string]netInfo   // the network's, by container
}

// Forget drops what is known of a container's health and its network:
// the next run asks again, and has the network made again when it was
// removed with the container (recreate, disable, Reconcile).
func Forget(name string) {
	healthy.Lock()
	for k := range healthy.until {
		if strings.HasPrefix(k, name+"\x00") {
			delete(healthy.until, k)
		}
	}
	for k := range healthy.gw {
		if strings.HasPrefix(k, name+"\x00") {
			delete(healthy.gw, k)
		}
	}
	healthy.Unlock()
}

// Ensure has the account's container running and answering: made when
// there is none, started when stopped, and Claude Code asked its version
// in it. An error is the run's: the run never goes to this machine's
// Claude Code instead (the owner's call, 2026-12-07).
func (t *Target) Ensure(ctx context.Context) error {
	if !HostOK {
		return errors.New("Claude accounts run in containers on a Linux host only: on Docker Desktop a container reaches this computer's loopback, magpie's gateway included, without a key")
	}
	if err := os.MkdirAll(t.RunRoot, 0o700); err != nil {
		return err
	}
	// one at a time a container: two runs finding none made it twice
	mu, _ := ensuring.LoadOrStore(t.Name, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := t.daemonOK(ctx); err != nil {
		return err
	}
	if err := doodOK(ctx, t.Docker); err != nil {
		return err
	}
	t.dropStale()
	used(t.Name)
	if _, err := t.hostAddr(ctx); err != nil {
		return err
	}
	key := t.Name + "\x00" + t.Hash()
	if os.Remove(filepath.Join(t.RunRoot, recheck)) == nil {
		// a run's docker exec failed as docker does (the container
		// removed, stopped, or recreate run from the CLI): asked again
		Forget(t.Name)
	}
	healthy.Lock()
	ok := time.Now().Before(healthy.until[key])
	healthy.Unlock()
	if ok {
		return nil
	}
	if err := t.up(ctx); err != nil {
		log.Printf("claudectr: %s: %v", t.Name, err)
		return fmt.Errorf("the Claude account's container %s isn't up: %w", t.Name, err)
	}
	if err := t.health(ctx); err != nil {
		log.Printf("claudectr: %s doesn't answer: %v", t.Name, err)
		return fmt.Errorf("the Claude account's container %s doesn't answer: %w", t.Name, err)
	}
	healthy.Lock()
	if healthy.until == nil {
		healthy.until, healthy.gw = map[string]time.Time{}, map[string]netInfo{}
	}
	healthy.until[key] = time.Now().Add(healthyFor)
	healthy.gw[t.Name+"\x00"+t.Network] = t.net
	healthy.Unlock()
	return nil
}

// hostAddr has the containers' network made and fenced (fenceNet), and
// sets Gateway and AddHost from it, as the container is made; it is the
// gateway address. What is kept of the network (a run's before) is read
// again once when its fence can't go up: the network may have been made
// again (another bridge), or named another in the file.
func (t *Target) hostAddr(ctx context.Context) (string, error) {
	gw, err := t.hostAddrOnce(ctx)
	if err == nil {
		return gw, nil
	}
	healthy.Lock()
	delete(healthy.gw, t.Name+"\x00"+t.Network)
	healthy.Unlock()
	if gw, err2 := t.hostAddrOnce(ctx); err2 == nil {
		return gw, nil
	}
	return "", err
}

// hostAddrOnce is hostAddr with what is kept of the network as it is.
func (t *Target) hostAddrOnce(ctx context.Context) (string, error) {
	healthy.Lock()
	n, ok := healthy.gw[t.Name+"\x00"+t.Network]
	healthy.Unlock()
	if !ok {
		var err error
		if n, err = t.network(ctx); err != nil {
			return "", err
		}
	}
	t.net = n
	gw := n.gw
	t.Gateway = gw
	t.AddHost = "host-gateway"
	if runtime.GOOS == "linux" && gw != "" {
		// the network's own gateway, where the callback listener is: the
		// default host-gateway is docker0's, another network's
		t.AddHost = gw
	}
	rootless, err := t.rootless(ctx)
	if err != nil {
		return "", err
	}
	t.NetNS = NetNS{}
	if rootless {
		// the gateway is in RootlessKit's namespace, where the callback
		// listener and magpie's proxy are made (NetNS.Listen); and the
		// container's uid 0 is this user, whose the account's folder is
		if t.NetNS, err = t.rootlessNS(); err != nil {
			return "", err
		}
		t.Spec = t.Spec.rootless()
	}
	// before the container is made or a run goes in: what it sends this
	// computer reaches the callback and the proxy alone
	if err := fenceNet(ctx, t.NetNS, gw, n.bridge, n.v6); err != nil {
		return "", err
	}
	return gw, nil
}

// rootlessNS is the namespace of the rootless daemon t's docker reaches.
func (t *Target) rootlessNS() (NetNS, error) {
	sock, err := t.Docker.daemonSocket()
	if err != nil {
		return NetNS{}, err
	}
	return rootlessNS(sock)
}

// rootless is the spec as a rootless daemon runs it: uid and gid 0, which
// it maps to this user, where the file sets none. Any other uid is a
// subordinate id of this user's, which can't write the account's folder
// (0700, this user's), nor be read back when it writes a file there; a
// uid or gid the file sets is kept, and the health check says when it
// can't write.
func (s Spec) rootless() Spec {
	zero := 0
	if !s.uidSet {
		s.UID = &zero
	}
	if !s.gidSet {
		s.GID = &zero
	}
	return s
}

// lastUsed is when a run last asked for each container (Ensure), for
// idleStopMinutes; a container not asked since magpie started counts from
// then.
var lastUsed struct {
	sync.Mutex
	at    map[string]time.Time
	since time.Time
}

func init() { lastUsed.since = time.Now() }

func used(name string) {
	lastUsed.Lock()
	if lastUsed.at == nil {
		lastUsed.at = map[string]time.Time{}
	}
	lastUsed.at[name] = time.Now()
	lastUsed.Unlock()
}

// usedLately is whether a run asked for the container in the last minute:
// its run may be about to start in it, not counted yet (it takes its room
// after Ensure).
func usedLately(name string) bool {
	lastUsed.Lock()
	defer lastUsed.Unlock()
	at, ok := lastUsed.at[name]
	return ok && time.Since(at) < time.Minute
}

func usedAt(name string) time.Time {
	lastUsed.Lock()
	defer lastUsed.Unlock()
	if at, ok := lastUsed.at[name]; ok {
		return at
	}
	return lastUsed.since
}

// recheck, in an account's run folder, is a shim's word that its docker
// exec failed as docker does: the next Ensure asks the container again.
const recheck = ".recheck"

// desktopOK lets a test run on Docker Desktop (ctrreal).
var desktopOK = false

// daemons are the docker daemons found fit, by how they are reached.
var daemons sync.Map

// daemonOK is whether the docker daemon is one containers may run on:
// not Docker Desktop's VM (linuxkit), whatever the host (Linux has a
// Docker Desktop too), and not reached over TCP without TLS, which would
// carry each run's token in the clear.
func (t *Target) daemonOK(ctx context.Context) error {
	host := t.Docker.Host
	if host == "" && t.Docker.Context == "" {
		host = os.Getenv("DOCKER_HOST")
	}
	if strings.HasPrefix(host, "tcp://") && os.Getenv("DOCKER_TLS_VERIFY") == "" {
		return fmt.Errorf("docker at %s is reached over TCP without TLS, which would carry each run's token in the clear", host)
	}
	key := t.daemonKey(host)
	if _, ok := daemons.Load(key); ok {
		return nil
	}
	out, err := t.Docker.out(ctx, "info", "-f", "{{.OperatingSystem}} {{.KernelVersion}}\n{{json .SecurityOptions}}")
	if err != nil {
		return err
	}
	if !desktopOK && (strings.Contains(out, "Docker Desktop") || strings.Contains(out, "linuxkit")) {
		return errors.New("docker here is Docker Desktop, whose containers reach this computer's loopback, magpie's gateway included, without a key: Claude accounts run in containers on a Linux host's own docker only")
	}
	daemons.Store(key, rootlessSaid(out))
	return nil
}

// rootlessSaid is whether docker info's answer (daemonOK's format) names
// rootless among its security options, read as the list they are.
func rootlessSaid(out string) bool {
	_, last, ok := strings.Cut(out, "\n")
	var opts []string
	if !ok || json.Unmarshal([]byte(strings.TrimSpace(last)), &opts) != nil {
		return false
	}
	return slices.Contains(opts, "name=rootless")
}

// daemonKey is how the daemon is reached, host DOCKER_HOST's or the
// file's, for daemons.
func (t *Target) daemonKey(host string) string {
	if t.Docker.Via != "" {
		// the guard's socket names the daemon it is in front of
		return t.Docker.CLI + "\x00" + t.Docker.Via
	}
	return t.Docker.CLI + "\x00" + t.Docker.Context + "\x00" + host
}

// rootless is whether the daemon is rootless (daemonOK's word), asked
// when not known yet (Reconcile's look).
func (t *Target) rootless(ctx context.Context) (bool, error) {
	if err := t.daemonOK(ctx); err != nil {
		return false, err
	}
	host := t.Docker.Host
	if host == "" && t.Docker.Context == "" {
		host = os.Getenv("DOCKER_HOST")
	}
	v, _ := daemons.Load(t.daemonKey(host))
	r, _ := v.(bool)
	return r, nil
}

// dropStale removes the leases magpie left in the run folder when it was
// killed: the wrapper ended their runs long ago.
func (t *Target) dropStale() {
	ents, _ := os.ReadDir(t.RunRoot)
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), ".lease-") {
			if id, ok := strings.CutPrefix(e.Name(), pidPrefix); ok {
				// a run's pid goes with its lease, however long it runs
				if _, err := os.Lstat(filepath.Join(t.RunRoot, ".lease-"+id)); errors.Is(err, os.ErrNotExist) {
					_ = os.Remove(filepath.Join(t.RunRoot, e.Name()))
				}
			}
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > 10*time.Minute {
			_ = os.Remove(filepath.Join(t.RunRoot, e.Name()))
		}
	}
}

// network has the container's network made, internal (its only way out
// is magpie's proxy on its gateway, Proxied): its IPv4 gateway address,
// its bridge's name (the fence's, fenceNet) and whether it has IPv6. A
// network of the name that has a way out of its own is refused.
func (t *Target) network(ctx context.Context) (netInfo, error) {
	// the bridge is br- and the id's first 12, unless the network names
	// its own
	format := "{{.Internal}} {{range .IPAM.Config}}{{.Gateway}} {{end}}\n{{.Id}} {{index .Options \"com.docker.network.bridge.name\"}}"
	out, err := t.Docker.out(ctx, "network", "inspect", "-f", format, t.Network)
	if err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "not found") && !strings.Contains(strings.ToLower(err.Error()), "no such") {
			return netInfo{}, err
		}
		// no container of one account talks to another's, and none
		// reaches anywhere but this computer
		if _, err := t.Docker.out(ctx, "network", "create", "--driver", "bridge", "--internal", "--opt", "com.docker.network.bridge.enable_icc=false", t.Network); err != nil {
			return netInfo{}, err
		}
		if out, err = t.Docker.out(ctx, "network", "inspect", "-f", format, t.Network); err != nil {
			return netInfo{}, err
		}
	}
	first, second, _ := strings.Cut(out, "\n")
	f := strings.Fields(first)
	if len(f) == 0 || f[0] != "true" {
		return netInfo{}, fmt.Errorf("docker network %s has a way out of its own (not --internal): remove it (`docker network rm %s`) and magpie makes it again", t.Network, t.Network)
	}
	var n netInfo
	for _, g := range f[1:] {
		if ip := net.ParseIP(g); ip != nil && ip.To4() != nil {
			if n.gw == "" {
				n.gw = g
			}
		} else if ip != nil {
			n.v6 = true
		}
	}
	// a network that names no bridge of its own: docker's template prints
	// "<no value>" for the option (or nothing)
	id := strings.Fields(strings.ReplaceAll(second, "<no value>", ""))
	switch {
	case len(id) == 2:
		n.bridge = id[1]
	case len(id) == 1 && len(id[0]) >= 12:
		n.bridge = "br-" + id[0][:12]
	}
	if !bridgeName.MatchString(n.bridge) {
		return netInfo{}, fmt.Errorf("docker network %s: its bridge isn't known (%q), so it can't be fenced off this computer's other services", t.Network, clip(second))
	}
	return n, nil
}

// netInfo is what network found of a network.
type netInfo struct {
	gw, bridge string
	v6         bool
}

// up has the container running: made, started, or made again from the
// settings when a stopped one was made from others. A running one made
// from others is kept (a run may be in it), and said so.
func (t *Target) up(ctx context.Context) error {
	out, err := t.Docker.out(ctx, "inspect", "--type", "container", "-f", `{{.State.Running}} {{index .Config.Labels "magpie.spec"}}`, t.Name)
	if err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "no such") {
			return err
		}
		return t.create(ctx)
	}
	running, spec, _ := strings.Cut(out, " ")
	switch {
	case running == "true" && spec != t.Hash():
		log.Printf("claudectr: %s was made from other settings; it goes on as it is until it is idle, when it is made again (or `magpie claude-ctr recreate %s`)", t.Name, t.Email)
		return nil
	case running == "true":
		return nil
	case spec != t.Hash() && !t.imageThere(ctx):
		// made from other settings, but the image it would be made again
		// from isn't built yet (a magpie whose Dockerfile changed, a locale
		// named since, T-355 review H2): it runs as it was rather than be
		// removed and not made again
		imageMissing(t.Image)
	case spec != t.Hash():
		if _, err := t.Docker.out(ctx, "rm", "-f", t.Name); err != nil {
			return err
		}
		return t.create(ctx)
	}
	_, err = t.Docker.out(ctx, "start", t.Name)
	return err
}

// imageThere is whether the image t is made from is built here; a failed
// look counts as there, so a daemon that can't be asked doesn't hold a
// container back for good.
func (t *Target) imageThere(ctx context.Context) bool {
	_, err := t.Docker.out(ctx, "image", "inspect", "-f", "{{.Id}}", t.Image)
	return err == nil || !strings.Contains(strings.ToLower(err.Error()), "no such")
}

// missingSaid are the images imageMissing has logged, each once.
var missingSaid sync.Map

// imageMissing logs, once an image, that containers made from other
// settings wait for it to be built.
func imageMissing(image string) {
	if _, said := missingSaid.LoadOrStore(image, true); !said {
		log.Printf("claudectr: %s isn't built: the accounts' containers made from other settings go on as they are until it is (run `magpie claude-ctr image build`)", image)
	}
}

func (t *Target) create(ctx context.Context) error {
	_, err := t.Docker.out(ctx, t.createArgs()...)
	if err != nil && strings.Contains(err.Error(), t.Image) {
		return fmt.Errorf("%w (build the image with `magpie claude-ctr image build`)", err)
	}
	return err
}

// health has the container's magpie check the account's folders are its
// to write, and Claude Code say its version.
func (t *Target) health(ctx context.Context) error {
	_, err := t.Docker.out(ctx, "exec", "--user", t.Spec.user(), t.Name, t.Helper, RunCommand,
		"--health", t.Spec.ctrConfig(), ctrRunRoot, "--", t.Claude, "--version")
	return err
}

// Recreate removes the account's container: the next run makes it again
// from the settings, in the gateway too (recheck).
func (t *Target) Recreate(ctx context.Context) error {
	Forget(t.Name)
	if t.RunRoot != "" {
		_ = os.WriteFile(filepath.Join(t.RunRoot, recheck), nil, 0o600)
	}
	_, err := t.Docker.out(ctx, "rm", "-f", t.Name)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "no such") {
		return nil
	}
	return err
}

// State is docker's word for the container's state ("running",
// "exited"), "" when there is none.
func (t *Target) State(ctx context.Context) (string, error) {
	out, err := t.Docker.out(ctx, "inspect", "--type", "container", "-f", "{{.State.Status}}", t.Name)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "no such") {
		return "", nil
	}
	return out, err
}

// pidPrefix starts the file, beside a run's lease, that the wrapper writes
// the run's pid in the container to.
const pidPrefix = ".pid-"

// procRoot is where RunRSS has the container's magpie read processes,
// "" for its own /proc (tests).
var procRoot = ""

// RunRSS is what the run whose id is id holds resident in spec's
// container, in bytes: its session's processes, summed by the container's
// magpie from /proc. A run's own, not its container's cgroup, whose
// memory.current counts the page cache and the tmpfs (Claude Code's 285 MB
// binary read once is charged there), and every other run.
func RunRSS(ctx context.Context, spec ShimSpec, id string) (int64, error) {
	if !runIDRe.MatchString(id) {
		return 0, errors.New("no run id")
	}
	args := []string{"exec", "--user", spec.User, spec.Name, spec.Helper, RunCommand, "--rss", "--id", id, "--pids", spec.Pids}
	if procRoot != "" {
		args = append(args, "--proc", procRoot)
	}
	out, err := spec.Docker.out(ctx, args...)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("the run's memory: %q", clip(out))
	}
	return n, nil
}
