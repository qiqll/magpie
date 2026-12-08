//go:build ctrreal && unix

package claudectr

// The ctrreal tests run a real container, on this machine's docker, with
// a stand-in for Claude Code:
//
//	GOCACHE=$(go env GOCACHE) DOCKER_HOST=$(docker context inspect -f '{{.Endpoints.docker.Host}}') \
//	  go test -tags ctrreal -run CtrReal ./internal/claudectr
//
// The test's HOME is its own, so the docker CLI finds no context: give it
// DOCKER_HOST. They need the debian:trixie-slim image already pulled
// (nothing is pulled); GOCACHE builds the container's magpie quickly. Docker Desktop is let through for them
// (HostOK): they reach nothing on the host but their own files.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/brand"
	"github.com/yetone/magpie/internal/testenv"
)

// realClaude stands in for Claude Code in the container: --version, a
// "hang" that writes got-term on SIGTERM, else its input echoed; each
// run writes its environment, folder and uid to $CLAUDE_FC_OUT.
const realClaude = `#!/bin/sh
if [ "$1" = "--version" ]; then echo "2.1.999 (Claude Code)"; exit 0; fi
out=$CLAUDE_FC_OUT
env > "$out/env"
pwd > "$out/pwd"
id -u > "$out/uid"
trap 'echo term > "$out/got-term"; exit 143' TERM
echo started > "$out/started"
if [ "$1" = "hang" ]; then while :; do sleep 0.05; done; fi
cat
`

func realTarget(t *testing.T) *Target {
	t.Helper()
	if out, err := exec.Command("docker", "run", "--rm", "--pull", "never", "debian:trixie-slim", "true").CombinedOutput(); err != nil {
		t.Skipf("no docker, or no debian:trixie-slim image (the test's HOME is its own: pass DOCKER_HOST): %v %.300s", err, out)
	}
	was, wasDesktop := HostOK, desktopOK
	HostOK, desktopOK = true, true
	t.Cleanup(func() { HostOK, desktopOK = was, wasDesktop })
	helper := filepath.Join(ToolsDir(), "bin", "1.2.3", brand.Name())
	build := exec.Command("go", "build", "-o", helper, "./testdata/ctrhelper")
	build.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the container's magpie: %v\n%s", err, out)
	}
	testenv.Program(t, filepath.Join(ToolsDir(), "claude", "2.1.999", "claude"), realClaude)
	email := fmt.Sprintf("ctrreal-%d@example.com", time.Now().UnixNano())
	c := Config{Enabled: true, Image: "debian:trixie-slim", Network: fmt.Sprintf("magpie-ctrreal-%d", time.Now().UnixNano()),
		Accounts: map[string]Spec{email: {Enabled: on()}}}
	// where the gateway keeps it: magpie's guard mounts no other folder
	configDir := filepath.Join(AccountsDir(), AccountKey(email))
	work := filepath.Join(os.Getenv("HOME"), "magpie-claude-work")
	for _, d := range []string{configDir, work} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	tg, err := NewTarget(c, configDir, work, "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	tg.TTL = 3000
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", tg.Name).Run()
		_ = exec.Command("docker", "network", "rm", tg.Network).Run()
		Forget(tg.Name)
	})
	if err := tg.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	return tg
}

func realShim(t *testing.T, tg *Target, out string, args ...string) *exec.Cmd {
	t.Helper()
	self, _ := os.Executable()
	spec, _ := json.Marshal(tg.ShimSpec())
	cmd := exec.Command(self, append([]string{ExecCommand, "--", tg.Claude}, args...)...)
	cmd.Env = append(os.Environ(), ShimEnv+"="+string(spec), "CLAUDE_FC_OUT="+out,
		"CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-CTRREAL", "CLAUDE_CONFIG_DIR="+tg.ConfigDir, "TERM_PROGRAM=iTerm.app")
	cmd.Dir = tg.HostWork
	return cmd
}

func outDir(t *testing.T, tg *Target) string {
	t.Helper()
	out, err := os.MkdirTemp(tg.RunRoot, "out-")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(out, 0o777)
	return out
}

func TestCtrRealRun(t *testing.T) {
	tg := realTarget(t)
	out := outDir(t, tg)
	cmd := realShim(t, tg, out)
	cmd.Stdin = strings.NewReader("hello\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil || stdout.String() != "hello\n" {
		t.Fatalf("%v %q %s", err, stdout.String(), stderr.String())
	}
	env := read(t, filepath.Join(out, "env"))
	for _, want := range []string{"CLAUDE_CONFIG_DIR=/home/dev/.claude\n", "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-CTRREAL\n", "HOME=/home/dev\n", "SHELL=/bin/bash\n"} {
		if !strings.Contains(env, want) {
			t.Errorf("no %q in\n%s", want, env)
		}
	}
	if strings.Contains(env, "TERM_PROGRAM") || strings.Contains(env, os.Getenv("HOME")) {
		t.Errorf("this machine's environment went in:\n%s", env)
	}
	if pwd := strings.TrimSpace(read(t, filepath.Join(out, "pwd"))); pwd != "/home/dev/work" {
		t.Errorf("pwd %s", pwd)
	}
	if uid := strings.TrimSpace(read(t, filepath.Join(out, "uid"))); uid != "1000" {
		t.Errorf("uid %s", uid)
	}
}

func TestCtrRealTermEndsTheRun(t *testing.T) {
	tg := realTarget(t)
	out := outDir(t, tg)
	cmd := realShim(t, tg, out, "hang")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFile(t, filepath.Join(out, "started"))
	start := time.Now()
	_ = cmd.Process.Signal(syscall.SIGTERM)
	waitFile(t, filepath.Join(out, "got-term"))
	if code := exitCode(t, cmd); code != 143 {
		t.Fatalf("exit %d", code)
	}
	t.Logf("ended %s after the SIGTERM", time.Since(start).Round(time.Millisecond))
	if left, _ := exec.Command("docker", "exec", tg.Name, "ls", "-A", tg.Pids).Output(); len(bytes.TrimSpace(left)) > 0 {
		t.Fatalf("pid files left: %s", left)
	}
}

func TestCtrRealLeaseEndsAnOrphanedRun(t *testing.T) {
	tg := realTarget(t)
	out := outDir(t, tg)
	cmd := realShim(t, tg, out, "hang")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFile(t, filepath.Join(out, "started"))
	// magpie gone without a word: the shim killed, its docker CLI left
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	start := time.Now()
	waitFile(t, filepath.Join(out, "got-term"))
	t.Logf("the lease ended the run %s after magpie went", time.Since(start).Round(time.Millisecond))
}

// docker's own ps gives the account and spec labels Reconcile reads (its
// Labels is one string, which index fails on), and the container's magpie
// says what a run's session holds resident from the container's /proc.
func TestCtrRealReconcileReadsAndRunRSS(t *testing.T) {
	tg := realTarget(t)
	ctrs, err := tg.Docker.containers(context.Background(), tg.Name)
	if err != nil {
		t.Fatal(err)
	}
	if len(ctrs) != 1 || ctrs[0][0] != tg.Name || ctrs[0][1] != tg.Account || ctrs[0][2] != tg.Hash() || ctrs[0][3] != "running" {
		t.Fatalf("ps: %q, want %s %s %s running", ctrs, tg.Name, tg.Account, tg.Hash())
	}
	out := outDir(t, tg)
	cmd := realShim(t, tg, out, "hang")
	cmd.Env = append(cmd.Env, RunEnv+"=00ff00ff00ff00ff")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Signal(syscall.SIGTERM); _ = cmd.Wait() })
	waitFile(t, filepath.Join(out, "started"))
	n, err := RunRSS(context.Background(), tg.ShimSpec(), "00ff00ff00ff00ff")
	if err != nil || n <= 0 || n > 64<<20 {
		t.Fatalf("the run's memory: %d %v", n, err)
	}
	if pid := RunPID(tg.RunRoot, "00ff00ff00ff00ff"); pid <= 1 {
		t.Fatalf("the run's pid in the container: %d", pid)
	}
}

// Through magpie's guard the real docker makes nothing it doesn't, and the
// account's container is on a network with no way out of its own.
func TestCtrRealGuardAndNoWayOut(t *testing.T) {
	tg := realTarget(t)
	ctx := context.Background()
	for _, args := range [][]string{
		{"run", "--rm", "-v", "/:/h", "debian:trixie-slim", "true"},
		{"run", "--rm", "--privileged", "debian:trixie-slim", "true"},
		{"exec", "--privileged", tg.Name, "true"},
		{"network", "create", "magpie-ctrreal-out"},
	} {
		if out, err := tg.Docker.out(ctx, args...); err == nil || !strings.Contains(err.Error(), "guard") {
			t.Errorf("%q: %q %v", args, out, err)
		}
	}
	if out, err := exec.Command("docker", "exec", tg.Name, "bash", "-c", "timeout 5 bash -c 'echo > /dev/tcp/1.1.1.1/443' && echo out").CombinedOutput(); err == nil || strings.Contains(string(out), "out\n") {
		t.Fatalf("the container reached out on its own: %s", out)
	}
}

// A sign-in's one-off container (docker run --rm -i: attach, start, wait)
// runs through magpie's guard on the real docker: its input goes in, its
// output comes out, and it is removed.
func TestCtrRealSignInThroughTheGuard(t *testing.T) {
	realTarget(t) // the tools, and HostOK and desktopOK
	net0 := fmt.Sprintf("magpie-ctrreal-%d", time.Now().UnixNano())
	l, err := NewSignIn(Config{Enabled: true, SignIn: "container", Image: "debian:trixie-slim", Network: net0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "network", "rm", l.Network).Run() })
	if err := l.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	signin, err := os.MkdirTemp(AccountsDir(), "signin-")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(signin, 0o777)
	self, _ := os.Executable()
	cmd := exec.Command(self, LoginCommand, "--", "pasted")
	cmd.Env = append(os.Environ(), l.EnvValue(), "CLAUDE_CONFIG_DIR="+signin)
	cmd.Stdin = strings.NewReader("the-code\n")
	start := time.Now()
	got, err := cmd.CombinedOutput()
	// the stand-in writes its notes where it has no CLAUDE_FC_OUT (not
	// passed in): only its echo counts
	if err != nil || !strings.HasSuffix(string(got), "\nthe-code\n") {
		t.Fatalf("%v: %q", err, got)
	}
	t.Logf("signed in %s", time.Since(start).Round(time.Millisecond))
	if left, _ := exec.Command("docker", "ps", "-aq", "--filter", "label=magpie.claude.signin=1", "--filter", "network="+l.Network).Output(); len(bytes.TrimSpace(left)) > 0 {
		t.Fatalf("the sign-in's container is left: %s", left)
	}
}
