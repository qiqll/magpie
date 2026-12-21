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
	"net"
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
// run writes its environment, folder and uid to $CLAUDE_FC_OUT, or to
// its config folder where it has none (a sign-in's container, whose root
// is read-only: nothing passes CLAUDE_FC_OUT in).
const realClaude = `#!/bin/sh
if [ "$1" = "--version" ]; then echo "2.1.999 (Claude Code)"; exit 0; fi
out=${CLAUDE_FC_OUT:-$CLAUDE_CONFIG_DIR}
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
	was, wasDesktop, wasFirewall := HostOK, desktopOK, Firewall
	HostOK, desktopOK = true, true
	// on a Linux host the network is fenced for real (magpie as root, or
	// with CAP_NET_ADMIN and CAP_NET_RAW); Docker Desktop's bridges are
	// in its VM, where nothing here reaches
	Firewall = realFirewall
	if runtime.GOOS != "linux" {
		Firewall = func(context.Context, NetNS, FenceOp) error { return nil }
	}
	t.Cleanup(func() { HostOK, desktopOK, Firewall = was, wasDesktop, wasFirewall })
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
	l, err := NewSignIn(Config{Enabled: true, SignIn: "container", Image: "debian:trixie-slim", Network: net0}, Spec{})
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
	// stdout and stderr apart: docker attach writes the two streams in no
	// set order. stdout is the stand-in's echo exactly, so nothing else
	// (a chunked body's end) reached its input
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	start := time.Now()
	err = cmd.Run()
	if err != nil || stdout.String() != "the-code\n" || strings.Contains(stderr.String(), "cannot create") {
		t.Fatalf("%v: stdout %q stderr %q", err, stdout.String(), stderr.String())
	}
	t.Logf("signed in %s", time.Since(start).Round(time.Millisecond))
	// its notes are in the sign-in's folder, mounted as its config folder
	if b, err := os.ReadFile(filepath.Join(signin, "pwd")); err != nil || len(bytes.TrimSpace(b)) == 0 {
		t.Fatalf("the stand-in's notes aren't in the sign-in's folder: %q %v", b, err)
	}
	if left, _ := exec.Command("docker", "ps", "-aq", "--filter", "label=magpie.claude.signin=1", "--filter", "network="+l.Network).Output(); len(bytes.TrimSpace(left)) > 0 {
		t.Fatalf("the sign-in's container is left: %s", left)
	}
}

// On a Linux host an account's container reaches this computer at its
// network's gateway on the listeners magpie lets through alone: a service
// listening on every address (sshd, another magpie) is dropped, a
// listener let through answers, and the fence is gone once the network
// is removed and Reconcile's sweep has run.
func TestCtrRealFenceStopsTheHost(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Docker Desktop's bridges are in its VM: the fence is a Linux host's")
	}
	tg := realTarget(t)
	ctx := context.Background()
	every, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer every.Close()
	let, err := tg.NetNS.Listen(tg.Gateway)
	if err != nil {
		t.Fatal(err)
	}
	defer let.Close()
	for _, ln := range []net.Listener{every, let} {
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				c.Close()
			}
		}()
	}
	_, everyPort, _ := net.SplitHostPort(every.Addr().String())
	if err := OpenFence(tg.NetNS, tg.Gateway, let.Addr().String()); err != nil {
		t.Fatal(err)
	}
	reach := func(port string) bool {
		out, err := exec.Command("docker", "exec", tg.Name, "bash", "-c", "timeout 5 bash -c 'echo > /dev/tcp/"+tg.Gateway+"/"+port+"' && echo in").CombinedOutput()
		return err == nil && strings.Contains(string(out), "in\n")
	}
	_, letPort, _ := net.SplitHostPort(let.Addr().String())
	if !reach(letPort) {
		t.Fatalf("the listener let through isn't reached at %s:%s", tg.Gateway, letPort)
	}
	if reach(everyPort) {
		t.Fatalf("a service on every address is reached at %s:%s", tg.Gateway, everyPort)
	}
	if reach("22") {
		t.Errorf("sshd's port is reached at %s:22", tg.Gateway)
	}
	chain := fenceChain + tg.net.bridge
	if out, err := exec.Command("iptables", "-w", "5", "-S").CombinedOutput(); !tg.NetNS.Rootless() && (err != nil ||
		!strings.Contains(string(out), "-A INPUT -i "+tg.net.bridge+" -j "+chain+"\n") ||
		!strings.Contains(string(out), "-A "+chain+" -j DROP\n") ||
		!strings.Contains(string(out), "-A FORWARD -i "+tg.net.bridge+" -j DROP\n")) {
		t.Fatalf("no fence of %s: %v\n%s", tg.net.bridge, err, out)
	}
	_ = exec.Command("docker", "rm", "-f", tg.Name).Run()
	if out, err := exec.Command("docker", "network", "rm", tg.Network).CombinedOutput(); err != nil {
		t.Fatalf("network rm: %v %s", err, out)
	}
	if err := sweepFences(ctx, tg.NetNS); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("iptables", "-w", "5", "-S").CombinedOutput(); !tg.NetNS.Rootless() && (err != nil || strings.Contains(string(out), chain)) {
		t.Fatalf("the fence of the network removed is left: %v %s", err, out)
	}
}

// fenceHere's rules are iptables' own (iptables-nft or -legacy): run as
// root on Linux, with a bridge of the test's own, it puts the chain and
// INPUT's jump as -S prints them, and a sweep removes them once the
// bridge is gone.
func TestCtrRealFenceRulesHere(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 || iptablesBin("iptables") == "" {
		t.Skip("root on Linux, with iptables")
	}
	br := fmt.Sprintf("br-ct%d", time.Now().UnixNano()%1e9)
	if out, err := exec.Command("ip", "link", "add", "name", br, "type", "bridge").CombinedOutput(); err != nil {
		t.Skipf("no bridge made: %v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("ip", "link", "del", br).Run() })
	op := FenceOp{Do: "up", Bridge: br, Allow: []string{"172.21.0.1:39851"}, Rebuild: true}
	for range 2 {
		if err := fenceHere(op); err != nil {
			t.Fatal(err)
		}
		op.Rebuild = false
	}
	chain := fenceChain + br
	out, err := exec.Command("iptables", "-w", "5", "-S").CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"-A INPUT -i " + br + " -j " + chain + "\n", "-A FORWARD -i " + br + " -j DROP\n", "-A " + chain + " " + allowRule("172.21.0.1/32", 39851) + "\n", "-A " + chain + " -j DROP\n"} {
		if strings.Count(string(out), want) != 1 {
			t.Errorf("not once %q in\n%s", want, out)
		}
	}
	if err := exec.Command("ip", "link", "del", br).Run(); err != nil {
		t.Fatal(err)
	}
	if err := fenceHere(FenceOp{Do: "sweep"}); err != nil {
		t.Fatal(err)
	}
	if out, _ := exec.Command("iptables", "-w", "5", "-S").CombinedOutput(); strings.Contains(string(out), chain) {
		t.Fatalf("left after the sweep:\n%s", out)
	}
}
