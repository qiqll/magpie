//go:build unix

package claudectr

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/yetone/magpie/internal/lazyre"
	"github.com/yetone/magpie/internal/proc"
)

var runIDRe = lazyre.New(`^[0-9a-f]{1,32}$`)

// wrapper runs in the container, the docker exec's command: it starts the
// run's command in a session of its own and writes its pid, and ends that
// session on --signal (the shim's forward), once the lease the shim
// touches goes stale (magpie gone), and as the command exits (what it left
// running, as proc.Tree sweeps a group on the host).
func wrapper(args []string) int {
	fs := flag.NewFlagSet(RunCommand, flag.ContinueOnError)
	id := fs.String("id", "", "run id")
	lease := fs.String("lease", "", "lease file")
	ttl := fs.Int("ttl", 15000, "lease time to live, ms")
	pids := fs.String("pids", ctrPids, "pid folder")
	cwd := fs.String("cwd", "", "working folder, made when missing")
	sig := fs.String("signal", "", "send this signal to run id's session")
	health := fs.Bool("health", false, "check the folders before -- are writable, then run the command")
	killAfter := fs.Int("kill-after", 3000, "SIGKILL this long after a stale lease's SIGTERM, ms")
	delay := fs.Int("start-delay", 0, "wait this long before starting, ms (tests)")
	mem := fs.Bool("mem", false, "print the container's memory in use, in bytes")
	cgroup := fs.String("cgroup", "/sys/fs/cgroup", "the container's cgroup folder (tests)")
	sweepDir := fs.String("sweep", "", "remove what in this folder went unchanged --older seconds")
	older := fs.Int("older", 3600, "--sweep's age, seconds")
	if err := fs.Parse(args); err != nil {
		return 125
	}
	rest := fs.Args()
	switch {
	case *health:
		return checkHealth(rest)
	case *mem:
		return printMemory(*cgroup)
	case *sweepDir != "":
		return sweepOld(*sweepDir, time.Duration(*older)*time.Second)
	}
	if !runIDRe.MatchString(*id) {
		fmt.Fprintln(os.Stderr, RunCommand+": bad --id")
		return 125
	}
	pidFile := filepath.Join(*pids, *id+".pid")
	if *sig != "" {
		return signalRun(pidFile, *sig)
	}
	if len(rest) == 0 {
		fmt.Fprintln(os.Stderr, RunCommand+": no command")
		return 125
	}
	time.Sleep(time.Duration(*delay) * time.Millisecond)
	c := proc.Command(rest[0], rest[1:]...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if *cwd != "" {
		if err := os.MkdirAll(*cwd, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, RunCommand+":", err)
			return 125
		}
		c.Dir = *cwd
	}
	if err := os.MkdirAll(*pids, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, RunCommand+":", err)
		return 125
	}
	if err := c.Start(); err != nil {
		fmt.Fprintln(os.Stderr, RunCommand+":", err)
		return 127
	}
	sid := c.Process.Pid
	_ = os.WriteFile(pidFile, []byte(strconv.Itoa(sid)), 0o600)
	defer os.Remove(pidFile)
	if *lease != "" {
		// beside the lease, where the host reads it (RunPID): the pid in
		// the container's own namespace, for the gateway's list of runs
		at := filepath.Join(filepath.Dir(*lease), pidPrefix+*id)
		if f, err := os.OpenFile(at, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600); err == nil {
			_, _ = f.WriteString(strconv.Itoa(sid))
			_ = f.Close()
			defer os.Remove(at)
		}
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	tick := time.NewTicker(leaseCheck)
	defer tick.Stop()
	// the lease is judged by this process's clock: its mtime is the host's,
	// and a VM's clock drifts from it (after a sleep), so what counts is
	// how long the mtime has gone unchanged, never now minus the mtime
	var lastMtime time.Time
	lastChange := time.Now()
	missing := 0
	var termed time.Time
	for {
		select {
		case err := <-done:
			sweep(sid)
			return exitOf(err)
		case <-tick.C:
			if !termed.IsZero() {
				if time.Since(termed) >= time.Duration(*killAfter)*time.Millisecond {
					_ = syscall.Kill(-sid, syscall.SIGKILL)
				}
				continue
			}
			if *lease == "" {
				continue
			}
			stale := false
			st, err := os.Stat(*lease)
			switch {
			case err == nil:
				missing = 0
				if !st.ModTime().Equal(lastMtime) {
					lastMtime, lastChange = st.ModTime(), time.Now()
				}
				stale = time.Since(lastChange) > time.Duration(*ttl)*time.Millisecond
			case errors.Is(err, os.ErrNotExist):
				// gone twice running: the shim removed it, or it never was
				missing++
				stale = missing >= 2
			default:
				// a failed read is unknown, never stale
			}
			if stale {
				fmt.Fprintf(os.Stderr, "%s: the lease went stale; ending the run\n", RunCommand)
				_ = syscall.Kill(-sid, syscall.SIGTERM)
				termed = time.Now()
			}
		}
	}
}

// leaseCheck is how often the lease is looked at.
const leaseCheck = 250 * time.Millisecond

// sweep ends what the command left in its session.
func sweep(sid int) {
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if syscall.Kill(-sid, syscall.SIGKILL) != nil {
			return
		}
	}
}

func signalRun(pidFile, name string) int {
	s := map[string]syscall.Signal{"TERM": syscall.SIGTERM, "INT": syscall.SIGINT, "HUP": syscall.SIGHUP, "KILL": syscall.SIGKILL}[name]
	if s == 0 {
		return 125
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		// not started yet, or over: the shim tries again
		return 1
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid <= 1 {
		return 1
	}
	if err := syscall.Kill(-pid, s); err != nil {
		return 1
	}
	return 0
}

// checkHealth: every folder before -- can be written by this user, and the
// command after it runs.
func checkHealth(args []string) int {
	i := 0
	for ; i < len(args) && args[i] != "--"; i++ {
		f, err := os.CreateTemp(args[i], ".health-*")
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s can't be written by uid %d: %v (on rootless docker, the container's uid 0 is your user: set \"uid\": 0)\n", args[i], os.Getuid(), err)
			return 1
		}
		_ = f.Close()
		_ = os.Remove(f.Name())
	}
	if i+1 >= len(args) {
		return 0
	}
	c := proc.Command(args[i+1], args[i+2:]...)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	return exitOf(c.Run())
}

// printMemory prints what the container's cgroup uses, in bytes: cgroup
// v2's memory.current, else v1's memory.usage_in_bytes. Inside a container
// the cgroup folder is the container's own.
func printMemory(root string) int {
	for _, f := range []string{filepath.Join(root, "memory.current"), filepath.Join(root, "memory", "memory.usage_in_bytes")} {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil && n >= 0 {
			fmt.Println(n)
			return 0
		}
	}
	fmt.Fprintln(os.Stderr, RunCommand+": no cgroup memory under", root)
	return 1
}

// sweepOld removes what in dir went unchanged for older: what Claude
// Code's runs left in the container's /tmp (claude-<uid> folders, their
// task outputs), a tmpfs that holds memory until the container goes. A
// link is removed as a link.
func sweepOld(dir string, older time.Duration) int {
	ents, err := os.ReadDir(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, RunCommand+":", err)
		return 1
	}
	cut := time.Now().Add(-older)
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		if newest(p).After(cut) {
			continue
		}
		_ = os.RemoveAll(p)
	}
	return 0
}

// newest is the latest change under p, links not followed.
func newest(p string) time.Time {
	var at time.Time
	_ = filepath.WalkDir(p, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if fi, err := d.Info(); err == nil && fi.ModTime().After(at) {
			at = fi.ModTime()
		}
		return nil
	})
	return at
}
