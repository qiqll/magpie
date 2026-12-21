//go:build unix

package claudectr

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/testenv"
)

// fakeDockerScript stands in for the docker CLI, writing each call's
// arguments to dir/log. Its exec runs the command on this machine, as a
// child of its own, given only the -e names' values, as a container's
// process is; it ignores SIGTERM, as a run inside is untouched by one sent
// to the docker CLI. While dir/hold is there, an exec with a lease waits
// before its command starts (the wrapper not up yet); a health check is answered as
// a healthy container's. Its other commands answer from
// files: dir/state is the container's inspect, dir/run-fails fails run,
// dir/desktop makes info Docker Desktop's, dir/rootless a rootless
// daemon's.
const fakeDockerScript = `#!/bin/bash
dir=@DIR@
{ printf 'ARGV'; for a in "$@"; do printf ' %s' "$a"; done; printf '\n'; } >> "$dir/log"
while [ "$1" = "--context" ] || [ "$1" = "-H" ]; do shift 2; done
cmd=$1; shift
case "$cmd" in
exec)
  envs=()
  while :; do
    case "$1" in
      -i) shift ;;
      --user|-w) shift 2 ;;
      -e) envs+=("$2=${!2}"); shift 2 ;;
      *) break ;;
    esac
  done
  shift # the container
  case " $* " in *" --health "*) echo 2.1.10; exit 0 ;; esac
  case " $* " in *" --lease "*) while [ -f "$dir/hold" ]; do sleep 0.02; done ;; esac
  exec 3<&0
  ( exec env -i "${envs[@]}" "$@" <&3 ) &
  child=$!
  trap '' TERM
  wait $child
  exit $?
  ;;
inspect)
  if [ -f "$dir/state" ]; then cat "$dir/state"; exit 0; fi
  echo "Error: No such container: x" >&2; exit 1 ;;
network)
  case "$1" in
    inspect) printf 'true 172.30.0.1 \n%s <no value>\n' 0123456789abcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd ;;
  esac
  exit 0 ;;
run)
  if [ -f "$dir/run-fails" ]; then echo "Unable to find image 'img:1' locally" >&2; exit 125; fi
  spec=$(printf '%s\n' "$@" | sed -n 's/^magpie\.spec=//p')
  echo "true $spec" > "$dir/state"
  echo cafe ;;
start|rm) rm -f "$dir/state"; exit 0 ;;
image) [ -f "$dir/noimage" ] && { echo "Error: No such image: x" >&2; exit 1; }; exit 0 ;;
info)
  if [ -f "$dir/desktop" ]; then echo "Docker Desktop 6.10.14-linuxkit"
  elif [ -f "$dir/rootless" ]; then printf '%s\n' "Debian GNU/Linux 13 (trixie) 6.12.43+deb13-amd64" '["name=seccomp,profile=builtin","name=rootless","name=cgroupns"]'
  else echo "Debian GNU/Linux 13 (trixie) 6.12.43+deb13-amd64"; fi ;;
*) echo "fake docker: $cmd" >&2; exit 1 ;;
esac
`

// fakeDocker puts the fake docker first on PATH and is its folder.
func fakeDocker(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	testenv.Program(t, filepath.Join(dir, "docker"), strings.ReplaceAll(fakeDockerScript, "@DIR@", dir))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// fakeClaudeScript stands in for Claude Code in the container: it writes
// its environment, folder and arguments to $CLAUDE_FC_OUT, and says when
// it started and when a SIGTERM came. hang waits; stubborn waits and
// ignores SIGTERM; anything else echoes its input.
const fakeClaudeScript = `#!/bin/sh
out=$CLAUDE_FC_OUT
env > "$out/env"
pwd -P > "$out/pwd"
printf '%s\n' "$@" > "$out/args"
trap 'echo term > "$out/got-term"; exit 143' TERM
case "$1" in
  stubborn) trap '' TERM ;;
esac
echo started > "$out/started"
case "$1" in
  hang|stubborn) while :; do sleep 0.05; done ;;
esac
cat
`

// box is a container on this machine: its folders links to the host's,
// as mounts are, the work folder its own.
type box struct {
	root, hostRun, ctrRun, hostCfg, ctrCfg, hostWork, ctrWork, out, claude string
	spec                                                                   ShimSpec
}

func newBox(t *testing.T) *box {
	t.Helper()
	root := t.TempDir()
	b := &box{root: root,
		hostRun: filepath.Join(root, "host", "run"), ctrRun: filepath.Join(root, "ctr", "run"),
		hostCfg: filepath.Join(root, "host", "cfg"), ctrCfg: filepath.Join(root, "ctr", "cfg"),
		hostWork: filepath.Join(root, "host", "work"), ctrWork: filepath.Join(root, "ctr", "work"),
	}
	for _, d := range []string{b.hostRun, b.hostCfg, b.hostWork, filepath.Join(root, "ctr")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range [][2]string{{b.hostRun, b.ctrRun}, {b.hostCfg, b.ctrCfg}} {
		if err := os.Symlink(l[0], l[1]); err != nil {
			t.Fatal(err)
		}
	}
	b.out = filepath.Join(b.hostRun, "out")
	if err := os.Mkdir(b.out, 0o700); err != nil {
		t.Fatal(err)
	}
	b.claude = filepath.Join(root, "ctr", "claude")
	testenv.Program(t, b.claude, fakeClaudeScript)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b.spec = ShimSpec{Name: "magpie-claude-0123456789abcdef", User: "1000:1000", Helper: self,
		Maps: mapsOf([]Map{{Host: b.hostRun, Ctr: b.ctrRun, Mount: true}, {Host: b.hostCfg, Ctr: b.ctrCfg, Mount: true}, {Host: b.hostWork, Ctr: b.ctrWork}}),
		Work: b.ctrWork, RunRoot: b.hostRun, Pids: filepath.Join(root, "ctr", "pids"), Every: 100, TTL: 15000}
	// the gateway gives the shim its guard (NewTarget)
	if b.spec.Docker, err = (Docker{}).guarded(policy{}); err != nil {
		t.Fatal(err)
	}
	return b
}

// shimCmd is the shim, this test binary, running args in the box.
func (b *box) shimCmd(t *testing.T, env []string, args ...string) *exec.Cmd {
	t.Helper()
	self, _ := os.Executable()
	cmd := exec.Command(self, append([]string{ExecCommand, "--"}, args...)...)
	spec, _ := json.Marshal(b.spec)
	cmd.Env = append(append(os.Environ(), env...), ShimEnv+"="+string(spec), "CLAUDE_FC_OUT="+b.out)
	cmd.Dir = b.hostWork
	return cmd
}

// waitFile waits for path to be written, or fails.
func waitFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was never written", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// exitCode waits for cmd and is its code, failing past the deadline.
func exitCode(t *testing.T, cmd *exec.Cmd) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("still running")
		return -1
	}
}

// A run's environment goes into the container through -e NAME only: the
// token never on a command line (docker events show an exec's whole argv),
// nothing of this machine's (TERM_PROGRAM, TMPDIR, SSH_*), and every host
// path in a value or an argument the container's.
func TestShimPassesTheAllowListByNameOnly(t *testing.T) {
	dockerDir := fakeDocker(t)
	b := newBox(t)
	const token = "sk-ant-oat01-SECRET-T305"
	cmd := b.shimCmd(t, []string{"CLAUDE_CODE_OAUTH_TOKEN=" + token, "TERM_PROGRAM=iTerm.app", "TMPDIR=/private/tmp/x",
		"SSH_AUTH_SOCK=/tmp/agent", "__CF_USER_TEXT_ENCODING=0x1F5", "CLAUDE_CONFIG_DIR=" + b.hostCfg,
		"MAGPIE_CLAUDE_GUARD=" + filepath.Join(b.hostRun, "r1", "guard.json")},
		b.claude, "--mcp-config", `{"mcpServers":{"magpie":{"command":"/opt/x","args":["claude-mcp-helper","`+filepath.Join(b.hostRun, "r1", "callback")+`"]}}}`,
		"--append-system-prompt-file", filepath.Join(b.hostRun, "r1", "append.md"))
	cmd.Stdin = strings.NewReader("hello\n")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if code := exitCode(t, cmd); code != 0 || stdout.String() != "hello\n" {
		t.Fatalf("exit %d, output %q", code, stdout.String())
	}
	log := read(t, filepath.Join(dockerDir, "log"))
	if strings.Contains(log, token) {
		t.Fatalf("the token is on a docker command line:\n%s", log)
	}
	if !strings.Contains(log, "-e CLAUDE_CODE_OAUTH_TOKEN ") {
		t.Fatalf("the token isn't passed by name:\n%s", log)
	}
	for _, n := range []string{"TERM_PROGRAM", "TMPDIR", "SSH_AUTH_SOCK", "__CF_USER_TEXT_ENCODING", ShimEnv, "PATH", "HOME"} {
		if strings.Contains(log, "-e "+n+" ") {
			t.Errorf("%s went into the container:\n%s", n, log)
		}
	}
	env := read(t, filepath.Join(b.out, "env"))
	for _, want := range []string{"CLAUDE_CODE_OAUTH_TOKEN=" + token, "CLAUDE_CONFIG_DIR=" + b.ctrCfg, "MAGPIE_CLAUDE_GUARD=" + b.ctrRun + "/r1/guard.json"} {
		if !strings.Contains(env, want+"\n") {
			t.Errorf("the run's environment has no %s:\n%s", want, env)
		}
	}
	for _, not := range []string{"TERM_PROGRAM=", "TMPDIR=", "SSH_AUTH_SOCK="} {
		if strings.Contains(env, not) {
			t.Errorf("the run's environment has %s:\n%s", not, env)
		}
	}
	args := read(t, filepath.Join(b.out, "args"))
	if strings.Contains(args, b.hostRun) || !strings.Contains(args, `"`+b.ctrRun+`/r1/callback"`) || !strings.Contains(args, b.ctrRun+"/r1/append.md") {
		t.Errorf("the arguments name the host's folders:\n%s", args)
	}
	if pwd, _ := filepath.EvalSymlinks(b.ctrWork); strings.TrimSpace(read(t, filepath.Join(b.out, "pwd"))) != pwd {
		t.Errorf("the run works in %s, not the container's work folder %s", read(t, filepath.Join(b.out, "pwd")), pwd)
	}
}

// A SIGTERM to the shim, which is all proc.Tree sends a run's root, ends
// the run inside: the docker CLI passes none on, so the shim has the
// wrapper send it.
func TestShimPassesTermIntoTheContainer(t *testing.T) {
	fakeDocker(t)
	b := newBox(t)
	cmd := b.shimCmd(t, nil, b.claude, "hang")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFile(t, filepath.Join(b.out, "started"))
	_ = cmd.Process.Signal(syscall.SIGTERM)
	waitFile(t, filepath.Join(b.out, "got-term"))
	if code := exitCode(t, cmd); code != 143 {
		t.Fatalf("exit %d, want Claude Code's 143", code)
	}
}

// A SIGTERM that comes before the wrapper has written its pid is tried
// again until it lands: the run doesn't go on, unended, for a stop that
// came early.
func TestShimTermBeforeTheRunStartsLands(t *testing.T) {
	dockerDir := fakeDocker(t)
	hold := filepath.Join(dockerDir, "hold")
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b := newBox(t)
	cmd := b.shimCmd(t, nil, b.claude, "hang")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// the exec is called, its command held
	waitFile(t, filepath.Join(dockerDir, "log"))
	_ = cmd.Process.Signal(syscall.SIGTERM)
	// a second try started: the first found no run and failed
	deadline := time.Now().Add(15 * time.Second)
	for strings.Count(read(t, filepath.Join(dockerDir, "log")), "--signal TERM") < 2 {
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatalf("the signal wasn't tried again:\n%s", read(t, filepath.Join(dockerDir, "log")))
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = os.Remove(hold)
	waitFile(t, filepath.Join(b.out, "got-term"))
	if code := exitCode(t, cmd); code != 143 {
		t.Fatalf("exit %d", code)
	}
}

// wrapperCmd is the wrapper, this test binary, running args with lease.
func (b *box) wrapperCmd(t *testing.T, lease string, extra []string, args ...string) *exec.Cmd {
	t.Helper()
	self, _ := os.Executable()
	a := append([]string{RunCommand, "--id", "abc123", "--lease", lease, "--pids", b.spec.Pids, "--cwd", b.ctrWork}, extra...)
	cmd := exec.Command(self, append(append(a, "--"), args...)...)
	cmd.Env = append(os.Environ(), "CLAUDE_FC_OUT="+b.out)
	return cmd
}

// A lease that stops changing (magpie killed, never to send the TERM)
// ends the run; one kept fresh doesn't.
func TestWrapperEndsTheRunWhenTheLeaseGoesStale(t *testing.T) {
	b := newBox(t)
	lease := filepath.Join(b.hostRun, ".lease-abc123")
	if err := os.WriteFile(lease, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := b.wrapperCmd(t, lease, []string{"--ttl", "600"}, b.claude, "hang")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFile(t, filepath.Join(b.out, "started"))
	// kept fresh past three of its lives: the run goes on
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		now := time.Now()
		_ = os.Chtimes(lease, now, now)
		if _, err := os.Stat(filepath.Join(b.out, "got-term")); err == nil {
			t.Fatal("a lease kept fresh ended the run")
		}
	}
	// then left alone
	waitFile(t, filepath.Join(b.out, "got-term"))
	if code := exitCode(t, cmd); code != 143 {
		t.Fatalf("exit %d", code)
	}
}

// A lease that is gone, and a run that ignores SIGTERM: the session is
// killed kill-after on.
func TestWrapperKillsARunThatIgnoresTerm(t *testing.T) {
	b := newBox(t)
	cmd := b.wrapperCmd(t, filepath.Join(b.hostRun, ".lease-none"), []string{"--kill-after", "300"}, b.claude, "stubborn")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFile(t, filepath.Join(b.out, "started"))
	if code := exitCode(t, cmd); code != 128+int(syscall.SIGKILL) {
		t.Fatalf("exit %d, want a SIGKILL's", code)
	}
}

// What the run left in its session ends as it exits.
func TestWrapperSweepsTheSession(t *testing.T) {
	b := newBox(t)
	child := filepath.Join(b.root, "child")
	script := "#!/bin/sh\n(trap '' HUP; while :; do sleep 0.05; done) &\necho $! > " + child + "\nexit 0\n"
	run := filepath.Join(b.root, "leaves")
	testenv.Program(t, run, script)
	cmd := b.wrapperCmd(t, "", nil, run)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if code := exitCode(t, cmd); code != 0 {
		t.Fatalf("exit %d", code)
	}
	pid := 0
	if _, err := fmt.Sscan(read(t, child), &pid); err != nil || pid <= 1 {
		t.Fatalf("no child pid: %q", read(t, child))
	}
	// gone once init has reaped it
	for end := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("pid %d, left in the run's session, outlived the run", pid)
		}
	}
}
