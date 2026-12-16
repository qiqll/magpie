package claudectr

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/claudecode"
)

// ReconcileEvery is how often the gateway has the containers follow the
// file and the saved accounts (Reconcile), besides once as it starts.
const ReconcileEvery = 10 * time.Minute

// signInOld is how long a sign-in's container may be left before
// Reconcile removes it: a sign-in waits for its code a few minutes, and
// the login shim removes its own as it ends.
const signInOld = time.Hour

// tmpOld is how long what Claude Code left in a container's /tmp, a tmpfs
// that holds the container's memory, goes unchanged before an idle
// container's is removed.
const tmpOld = time.Hour

// ctrTmp is the container's /tmp; a var for tests, whose fake docker runs
// the sweep on this machine.
var ctrTmp = "/tmp"

// Reconcile has the accounts' containers follow claude-containers.json and
// the saved accounts, and says what it did. A container of an account
// removed, handed over to Claude Code itself, or no longer turned on is
// removed; one made from other settings is made again; one idle past its
// idleStopMinutes is stopped; an idle one's /tmp is swept. The container
// of an account that can serve no run (dead: its sign-in lapsed, marked
// banned or disabled, or resting after authentication_failed) is stopped,
// not removed, ahead of a remake for other settings — its folder and the
// user's entry stay, and the next run starts it once the account can
// serve again. A container with a run in it (busy, or a lease touched
// lately: a run of another process) is left as it is until its next look.
// Old tools are removed. A machine that never had the file asks docker
// nothing, and a file that can't be read changes nothing: which accounts
// are on is unknown. The fences of networks gone are removed (sweep).
func Reconcile(ctx context.Context, version string, busy func(name string) bool, dead func(email string) bool) ([]string, error) {
	if !HostOK {
		return nil, nil
	}
	if _, err := os.Stat(Path()); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	c, err := Load()
	if err != nil {
		return nil, err
	}
	if c.Docker, err = c.Docker.guarded(c.policy()); err != nil {
		return nil, err
	}
	ctrs, err := c.Docker.containers(ctx, Prefix())
	if err != nil {
		return nil, err
	}
	var did []string
	for _, f := range ctrs {
		name, key, spec, state := f[0], f[1], f[2], f[3]
		if what := c.reconcileOne(ctx, version, name, key, spec, state, busy, dead); what != "" {
			did = append(did, name+": "+what)
		}
	}
	c.sweep(ctx)
	cleanTools(version)
	return did, nil
}

// removeWait bounds RemoveAccount's docker calls: a daemon that doesn't
// answer leaves the container to Reconcile.
const removeWait = 30 * time.Second

// RemoveAccount removes the container of a saved account whose config
// directory was just removed (provider's forgetClaudeDir: the account
// removed, handed over to Claude Code itself, or signed in afresh), at
// once rather than at Reconcile's next look. Its folder's mount is the
// removed directory, which one made again at that path isn't, and a
// handed-over account's refresh token is Claude Code's own now: a run in
// it ends with it. Its network goes too, and what this process knew of
// its health; another process's (the gateway's) asks again at its next
// run (recheck). The entry in claude-containers.json is the user's
// setting and stays. A machine that never had the file asks docker
// nothing, and a file that can't be read leaves it to Reconcile, which
// says why.
func RemoveAccount(user string) {
	if !HostOK || strings.TrimSpace(user) == "" {
		return
	}
	if _, err := os.Stat(Path()); errors.Is(err, os.ErrNotExist) {
		return
	}
	key := AccountKey(user)
	name := Prefix() + key
	c, err := Load()
	if err == nil {
		c.Docker, err = c.Docker.guarded(c.policy())
	}
	if err != nil {
		log.Printf("claudectr: %s's container is left to the next look: %v", name, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), removeWait)
	defer cancel()
	// one at a time with Ensure: a run asking for it now waits, and
	// makes it again from the folder as it is then
	mu, _ := ensuring.LoadOrStore(name, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	Forget(name)
	_, err = c.Docker.out(ctx, "rm", "-f", name)
	// a look for another process's run (the gateway's), once it is gone:
	// one before could find it still up and keep it healthy; the run
	// folder only where it is, never made for an account gone
	_ = os.WriteFile(filepath.Join(runsDir(), key, recheck), nil, 0o600)
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "no such") {
		log.Printf("claudectr: %s not removed, left to the next look: %v", name, err)
		return
	}
	// and its network, which nothing else is on
	_, _ = c.Docker.out(ctx, "network", "rm", c.policy().network+"-"+key)
}

// sweep removes the fences of networks that are gone (fence.go): those
// this look removed, an account's turned off, or one removed by hand.
func (c Config) sweep(ctx context.Context) {
	probe := &Target{Docker: c.Docker}
	rootless, err := probe.rootless(ctx)
	if err != nil {
		return
	}
	ns := NetNS{}
	if rootless {
		if ns, err = probe.rootlessNS(); err != nil {
			log.Printf("claudectr: the fences of removed networks are left: %v", err)
			return
		}
	}
	if err := sweepFences(ctx, ns); err != nil {
		log.Printf("claudectr: the fences of removed networks are left: %v", err)
	}
}

// containers are the containers whose names start with prefix: each its
// name, account label, spec label and state.
func (d Docker) containers(ctx context.Context, prefix string) ([][4]string, error) {
	out, err := d.out(ctx, "ps", "-a", "--filter", "name="+prefix, "--format",
		// ps's Labels is one string: .Label reads one (index fails on it)
		`{{.Names}}	{{.Label "magpie.claude.account"}}	{{.Label "magpie.spec"}}	{{.State}}`)
	if err != nil {
		return nil, err
	}
	var ctrs [][4]string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 || !strings.HasPrefix(f[0], prefix) {
			continue
		}
		ctrs = append(ctrs, [4]string{f[0], f[1], f[2], f[3]})
	}
	return ctrs, nil
}

// reconcileOne is Reconcile for one container, what it did ("" nothing).
func (c Config) reconcileOne(ctx context.Context, version, name, key, spec, state string, busy func(string) bool, dead func(string) bool) string {
	if at, ok := signInAt(name); ok {
		if time.Since(at) < signInOld {
			return ""
		}
		if _, err := c.Docker.out(ctx, "rm", "-f", name); err != nil {
			return "not removed: " + err.Error()
		}
		return "removed, a sign-in's left over"
	}
	if key == "" || name != Prefix()+key {
		// none of magpie's accounts' (another brand's, or not magpie's)
		return ""
	}
	// one at a time with Ensure: a run that asks for the container while
	// it is looked at waits, and finds it made again or gone
	mu, _ := ensuring.LoadOrStore(name, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	what, remake := c.reconcileLocked(ctx, version, name, key, spec, state, busy, dead)
	mu.(*sync.Mutex).Unlock()
	if remake != nil {
		if err := remake.Ensure(ctx); err != nil {
			return what + ", not made again: " + err.Error()
		}
		return what + ", made again"
	}
	return what
}

// reconcileLocked is reconcileOne under the container's Ensure lock; a
// Target to make again once it is let go (Ensure takes the lock).
func (c Config) reconcileLocked(ctx context.Context, version, name, key, spec, state string, busy func(string) bool, dead func(string) bool) (string, *Target) {
	dir := filepath.Join(AccountsDir(), key)
	_, err := os.Stat(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		// not known whether it is saved
		return "", nil
	}
	gone := err != nil
	inUse := busy(name) || usedLately(name)
	_, email, on := c.For(dir)
	if gone || !on {
		// a lease in the run folder doesn't keep it: the folder is the
		// container's to write, so its own code could touch one for ever
		if inUse {
			return "", nil
		}
		Forget(name)
		if _, err := c.Docker.out(ctx, "rm", "-f", name); err != nil {
			return "not removed: " + err.Error(), nil
		}
		// and its network, which nothing else is on
		_, _ = c.Docker.out(ctx, "network", "rm", c.policy().network+"-"+key)
		if gone {
			return "removed: its account is gone", nil
		}
		return "removed: its account doesn't run in a container", nil
	}
	nt, err := NewTarget(c, dir, "", version)
	if err != nil || nt == nil {
		return "", nil
	}
	running := state == "running"
	// its network's fence, mended even while the container is in use (a
	// run's long turn doesn't ask again); a network that can't be fenced
	// stops its container, since no run may go into one that reaches more
	if _, err := nt.hostAddr(ctx); err != nil {
		log.Printf("claudectr: %s: %v", name, err)
		if running {
			if _, err := c.Docker.out(ctx, "stop", name); err != nil {
				return "not stopped: its network can't be fenced: " + err.Error(), nil
			}
			return "stopped: its network can't be fenced", nil
		}
		return "", nil
	}
	if inUse || leaseFresh(filepath.Join(runsDir(), key)) {
		// in use now: its idle time counts from here
		used(name)
		return "", nil
	}
	if dead != nil && dead(email) {
		// its sign-in lapsed, the user marked it banned or disabled, or it
		// rests after authentication_failed: magpie sends it nothing, so
		// its container is stopped, not removed (nor made again for other
		// settings) — its folder and the user's entry stay, and once the
		// account can serve again its next run starts it (Ensure)
		if !running {
			return "", nil
		}
		Forget(name)
		if _, err := c.Docker.out(ctx, "stop", name); err != nil {
			return "not stopped: its account can serve no run (lapsed, banned, disabled or resting): " + err.Error(), nil
		}
		return "stopped: its account can serve no run (lapsed, banned, disabled or resting)", nil
	}
	if spec != nt.Hash() && !nt.imageThere(ctx) {
		// the image it would be made again from isn't built yet: kept as
		// it is, not removed to be made from nothing (T-355 review H2)
		imageMissing(nt.Image)
		return "", nil
	}
	if spec != nt.Hash() {
		Forget(name)
		if _, err := c.Docker.out(ctx, "rm", "-f", name); err != nil {
			return "not made again: " + err.Error(), nil
		}
		if !running {
			return "removed, made from other settings; its next run makes it again", nil
		}
		return "removed, made from other settings", nt
	}
	if !running {
		return "", nil
	}
	if n := nt.Spec.IdleStopMinutes; n > 0 && time.Since(usedAt(name)) >= time.Duration(n)*time.Minute {
		Forget(name)
		if _, err := c.Docker.out(ctx, "stop", name); err != nil {
			return "not stopped: " + err.Error(), nil
		}
		return "stopped, idle " + strconv.Itoa(n) + " minutes", nil
	}
	// idle: what runs left in its /tmp
	_, _ = c.Docker.out(ctx, "exec", "--user", nt.Spec.user(), name, nt.Helper, RunCommand,
		"--sweep", ctrTmp, "--older", strconv.Itoa(int(tmpOld/time.Second)))
	return "", nil
}

// leaseFresh is whether a run's lease in runRoot was touched lately: a run
// in the container, of this gateway or another.
func leaseFresh(runRoot string) bool {
	ents, _ := os.ReadDir(runRoot)
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), ".lease-") {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) < 30*time.Second {
			return true
		}
	}
	return false
}

// signInAt is when the sign-in container name was made, ok when it is one.
func signInAt(name string) (time.Time, bool) {
	rest, ok := strings.CutPrefix(name, Prefix()+"signin-")
	if !ok {
		return time.Time{}, false
	}
	sec, _, _ := strings.Cut(rest, "-")
	n, err := strconv.ParseInt(sec, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(n, 0), true
}

// overSaid is the Claude Code over claudecode.Highest the containers run
// that was logged, so that the reconcile loop says it once.
var overSaid struct {
	sync.Mutex
	v string
}

// sayOverHighest logs, once a version, that the containers run Claude
// Code v, over claudecode.Highest: its tap isn't loaded, so a container
// account reads no 5-hour or 7-day window from its replies, until tools
// update steps the tools folder back (T-344).
func sayOverHighest(v string) {
	overSaid.Lock()
	defer overSaid.Unlock()
	if overSaid.v == v {
		return
	}
	overSaid.v = v
	log.Printf("claude containers: Claude Code %s in %s is past %s and doesn't load magpie's tap, so container accounts read no 5-hour or 7-day window from replies: run `magpie claude-ctr tools update` to step back to %s", v, ToolsDir(), claudecode.Highest, claudecode.Highest)
}

// cleanTools removes all but the two newest Claude Codes (one over
// claudecode.Highest counting as older) and Linux
// magpies (and never this magpie's version: its runs use it), and copies
// left half-made.
func cleanTools(version string) {
	keepNewest(filepath.Join(ToolsDir(), "claude"), 2, claudecode.Better)
	keepNewest(filepath.Join(ToolsDir(), "bin"), 2, newerVersion, version)
	if v, err := newestClaude(ToolsDir()); err == nil && claudecode.OverHighest(v) {
		sayOverHighest(v)
	}
	parts, _ := filepath.Glob(filepath.Join(ToolsDir(), "bin", "*", ".part-*"))
	for _, p := range parts {
		if fi, err := os.Lstat(p); err == nil && time.Since(fi.ModTime()) > time.Hour {
			_ = os.Remove(p)
		}
	}
}
