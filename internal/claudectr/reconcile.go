package claudectr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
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
// idleStopMinutes is stopped; an idle one's /tmp is swept. A container
// with a run in it (busy, or a lease touched lately: a run of another
// process) is left as it is until its next look. Old tools are removed. A
// machine that never had the file asks docker nothing, and a file that
// can't be read changes nothing: which accounts are on is unknown.
func Reconcile(ctx context.Context, version string, busy func(name string) bool) ([]string, error) {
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
	out, err := c.Docker.out(ctx, "ps", "-a", "--filter", "name="+Prefix(), "--format",
		`{{.Names}}	{{index .Labels "magpie.claude.account"}}	{{index .Labels "magpie.spec"}}	{{.State}}`)
	if err != nil {
		return nil, err
	}
	var did []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 {
			continue
		}
		name, key, spec, state := f[0], f[1], f[2], f[3]
		if what := c.reconcileOne(ctx, version, name, key, spec, state, busy); what != "" {
			did = append(did, name+": "+what)
		}
	}
	cleanTools(version)
	return did, nil
}

// reconcileOne is Reconcile for one container, what it did ("" nothing).
func (c Config) reconcileOne(ctx context.Context, version, name, key, spec, state string, busy func(string) bool) string {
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
	if busy(name) || leaseFresh(filepath.Join(runsDir(), key)) || usedLately(name) {
		return ""
	}
	dir := filepath.Join(AccountsDir(), key)
	_, err := os.Stat(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		// not known whether it is saved
		return ""
	}
	gone := err != nil
	if _, _, on := c.For(dir); gone || !on {
		Forget(name)
		if _, err := c.Docker.out(ctx, "rm", "-f", name); err != nil {
			return "not removed: " + err.Error()
		}
		if gone {
			return "removed: its account is gone"
		}
		return "removed: its account doesn't run in a container"
	}
	nt, err := NewTarget(c, dir, "", version)
	if err != nil || nt == nil {
		return ""
	}
	if _, err := nt.hostAddr(ctx); err != nil {
		return ""
	}
	running := state == "running"
	if spec != nt.Hash() {
		Forget(name)
		if _, err := c.Docker.out(ctx, "rm", "-f", name); err != nil {
			return "not made again: " + err.Error()
		}
		if !running {
			return "removed, made from other settings; its next run makes it again"
		}
		if err := nt.Ensure(ctx); err != nil {
			return "removed, made from other settings, not made again: " + err.Error()
		}
		return "made again from the settings"
	}
	if !running {
		return ""
	}
	if n := nt.Spec.IdleStopMinutes; n > 0 && time.Since(usedAt(name)) >= time.Duration(n)*time.Minute {
		Forget(name)
		if _, err := c.Docker.out(ctx, "stop", name); err != nil {
			return "not stopped: " + err.Error()
		}
		return "stopped, idle " + strconv.Itoa(n) + " minutes"
	}
	// idle: what runs left in its /tmp
	_, _ = c.Docker.out(ctx, "exec", "--user", nt.Spec.user(), name, nt.Helper, RunCommand,
		"--sweep", ctrTmp, "--older", strconv.Itoa(int(tmpOld/time.Second)))
	return ""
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

// cleanTools removes all but the two newest Claude Codes and Linux
// magpies (and never this magpie's version: its runs use it), and copies
// left half-made.
func cleanTools(version string) {
	keepNewest(filepath.Join(ToolsDir(), "claude"), 2)
	keepNewest(filepath.Join(ToolsDir(), "bin"), 2, version)
	parts, _ := filepath.Glob(filepath.Join(ToolsDir(), "bin", "*", ".part-*"))
	for _, p := range parts {
		if fi, err := os.Lstat(p); err == nil && time.Since(fi.ModTime()) > time.Hour {
			_ = os.Remove(p)
		}
	}
}
