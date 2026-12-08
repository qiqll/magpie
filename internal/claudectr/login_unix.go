//go:build unix

package claudectr

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// login runs on the host in place of Claude Code for a sign-in: args are
// Claude Code's own (auth login …, auth status …), run in a one-off
// container (`docker run --rm -i`) whose config folder is the sign-in's
// folder, CLAUDE_CONFIG_DIR, mounted. Its input is passed in (the code a
// sign-in page shows, pasted), and it is the run's root: a SIGTERM (the
// sign-in canceled) removes the container, which a killed docker CLI
// leaves running.
func login(args []string) int {
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	spec, err := readLoginSpec()
	if err != nil {
		fmt.Fprintln(os.Stderr, LoginCommand+":", err)
		return 125
	}
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		fmt.Fprintf(os.Stderr, "%s: the sign-in's folder %q is not a folder\n", LoginCommand, dir)
		return 125
	}
	name := signInName(time.Now())
	c, err := spec.Docker.command(context.Background(), loginArgs(spec, name, dir, args)...)
	if err != nil {
		fmt.Fprintln(os.Stderr, LoginCommand+":", err)
		return 125
	}
	_, env := loginEnv(spec, dir)
	withEnv(c, env)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Start(); err != nil {
		fmt.Fprintln(os.Stderr, LoginCommand+":", err)
		return 125
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err := <-done:
		return exitOf(err)
	case <-sigs:
		rm := func() {
			if r, err := spec.Docker.command(context.Background(), "rm", "-f", name); err == nil {
				withEnv(r, env)
				_ = r.Run()
			}
		}
		rm()
		// a TERM before docker made the container: the CLI still makes it,
		// so it is ended first and the container removed again after
		_ = c.Process.Kill()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
		}
		rm()
		return 143
	}
}

// loginEnv is the docker CLI's environment for a sign-in in dir, and the
// names it passes in (-e NAME): magpie's variables for Claude Code and the
// proxy, CLAUDE_CONFIG_DIR as the container sees it; BROWSER and the
// rest of this machine's are left out.
func loginEnv(spec LoginSpec, dir string) (names, cli []string) {
	return split(os.Environ(), loginMaps(spec, dir))
}

func loginMaps(spec LoginSpec, dir string) []Map {
	return mapsOf([]Map{
		{Host: dir, Ctr: spec.Spec.ctrConfig(), Mount: true},
		{Host: spec.Tools, Ctr: ctrTools(), Mount: true},
	})
}

// loginArgs are `docker run`'s for a sign-in in dir: a one-off made as an
// account's container is (hardened, the same image and network), removed
// as it ends, with the sign-in's folder and the tools mounted and no value
// of a variable on its command line.
func loginArgs(spec LoginSpec, name, dir string, args []string) []string {
	s := spec.Spec
	out := append([]string{"run", "--rm", "-i", "--pull", "never", "--init", "--name", name}, s.hardened()...)
	out = append(out, "--network", spec.Network)
	if spec.AddHost != "" {
		out = append(out, "--add-host", "host.docker.internal:"+spec.AddHost)
	}
	out = append(out, "-v", dir+":"+s.ctrConfig()+":rw", "-v", spec.Tools+":"+ctrTools()+":ro")
	out = append(out, s.envArgs()...)
	names, _ := loginEnv(spec, dir)
	for _, n := range names {
		out = append(out, "-e", n)
	}
	out = append(out, "--label", "magpie.claude.signin=1", "-w", s.Home, spec.Image, spec.Claude)
	return append(out, args...)
}

// signInName is a sign-in's container's name: when it was made, so one
// left over is told by its name alone (Reconcile).
func signInName(now time.Time) string {
	return Prefix() + "signin-" + strconv.FormatInt(now.Unix(), 10) + "-" + runID()[:8]
}
