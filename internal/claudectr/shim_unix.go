//go:build unix

package claudectr

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// shim runs on the host in place of Claude Code (or the interactive mode's
// helper): args are the command and its arguments as the container runs
// them. It is proc.Tree's root, and stays the docker CLI's group: a
// SIGTERM, which proc.Tree sends the root alone, is passed into the
// container (docker exec passes no signal, and the CLI killed leaves the
// run going inside), and the group's SIGKILL after it takes the CLI too.
// The lease it touches ends the run inside when this goes without a word
// (magpie killed).
func shim(args []string) int {
	// first: a TERM before the handler would kill the shim at once, the
	// lease then the only end of the run inside
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, ExecCommand+": no command")
		return 125
	}
	spec, err := readShimSpec()
	if err != nil {
		fmt.Fprintln(os.Stderr, ExecCommand+":", err)
		return 125
	}
	id := os.Getenv(RunEnv)
	if !runIDRe.MatchString(id) {
		id = runID()
	}
	lease := filepath.Join(spec.RunRoot, ".lease-"+id)
	// made new, never through a link, and touched by its descriptor: the
	// folder is the container's to write, and a link put in its place
	// would have this machine touch whatever it names
	lf, err := os.OpenFile(lease, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, ExecCommand+": lease:", err)
		return 125
	}
	defer lf.Close()
	defer os.Remove(lease)
	// the wrapper writes the run's pid beside its lease (RunPID)
	defer os.Remove(filepath.Join(spec.RunRoot, pidPrefix+id))
	cwd := spec.Work
	if wd, err := os.Getwd(); err == nil {
		if c, ok := mapPath(spec.Maps, wd); ok {
			cwd = c
		}
	}
	names, cliEnv := split(os.Environ(), spec.Maps)
	ex := []string{"exec", "-i", "--user", spec.User}
	for _, n := range names {
		ex = append(ex, "-e", n) // the name only: its value stays in the CLI's env
	}
	ex = append(ex, spec.Name, spec.Helper, RunCommand, "--id", id, "--lease", mapOr(spec.Maps, lease),
		"--ttl", strconv.Itoa(spec.TTL), "--pids", spec.Pids, "--cwd", cwd, "--")
	for i, a := range args {
		if i > 0 && args[i-1] == "--mcp-config" {
			ex = append(ex, rewriteJSON(a, spec.Maps))
		} else {
			ex = append(ex, mapOr(spec.Maps, a))
		}
	}
	c, err := spec.Docker.command(context.Background(), ex...)
	if err != nil {
		fmt.Fprintln(os.Stderr, ExecCommand+":", err)
		return 125
	}
	withEnv(c, cliEnv)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Start(); err != nil {
		fmt.Fprintln(os.Stderr, ExecCommand+":", err)
		return 125
	}
	finished := make(chan struct{})
	done := make(chan error, 1)
	go func() { err := c.Wait(); close(finished); done <- err }()
	tick := time.NewTicker(time.Duration(spec.Every) * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			now := syscall.NsecToTimeval(time.Now().UnixNano())
			_ = syscall.Futimes(int(lf.Fd()), []syscall.Timeval{now, now})
		case s := <-sigs:
			// off the loop, so the lease is still touched, and tried until
			// it lands: a TERM can come before the wrapper wrote its pid
			go forward(spec, id, signalName(s), cliEnv, finished)
		case err := <-done:
			code := exitOf(err)
			if code == 125 || code == 126 || code == 127 {
				// docker's own failures (no such container, not running,
				// the command not there): the next run asks the container
				// again rather than trusting its last answer
				_ = os.WriteFile(filepath.Join(spec.RunRoot, recheck), nil, 0o600)
			}
			return code
		}
	}
}

// forward has the wrapper inside send sig to the run's session, again
// every forwardEvery until it does or the run is over.
func forward(spec ShimSpec, id, sig string, env []string, finished <-chan struct{}) {
	for {
		f, err := spec.Docker.command(context.Background(), "exec", "--user", spec.User, spec.Name, spec.Helper, RunCommand,
			"--signal", sig, "--id", id, "--pids", spec.Pids)
		if err == nil {
			withEnv(f, env)
			f.Stdout, f.Stderr = os.Stderr, os.Stderr
			if f.Run() == nil {
				return
			}
		}
		select {
		case <-finished:
			return
		case <-time.After(forwardEvery):
		}
	}
}

// forwardEvery is how soon a signal not yet delivered is tried again.
var forwardEvery = 200 * time.Millisecond

func signalName(s os.Signal) string {
	switch s {
	case syscall.SIGINT:
		return "INT"
	case syscall.SIGHUP:
		return "HUP"
	}
	return "TERM"
}

func mapOr(ms []Map, p string) string {
	if c, ok := mapPath(ms, p); ok {
		return c
	}
	return p
}

func runID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

// exitOf is the code a process that ended with err exits with: a signal's
// 128+n, as a shell has it.
func exitOf(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return ee.ExitCode()
	}
	return 125
}
