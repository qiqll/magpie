//go:build unix

package claudectr

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/brand"
	"github.com/yetone/magpie/internal/testenv"
)

// ctrDockerScript stands in for the docker CLI in Phase 2's tests, writing
// each call's arguments to dir/log. ps answers dir/ps; rm and stop are
// done (rm marks dir/removed). exec runs its command on this machine with
// the -e names' values, the tools folder's container path as this
// machine's; a health check is answered as a healthy container's. run -d
// makes the container (dir/state); a one-off run (a sign-in) runs
// dir/claude here, with its -e values and the mounts' container paths as
// this machine's.
const ctrDockerScript = `#!/bin/bash
dir=@DIR@
tools=@TOOLS@
ctools=@CTOOLS@
{ printf 'ARGV'; for a in "$@"; do printf ' %s' "$a"; done; printf '\n'; } >> "$dir/log"
while [ "$1" = "--context" ] || [ "$1" = "-H" ]; do shift 2; done
cmd=$1; shift
case "$cmd" in
ps) cat "$dir/ps" 2>/dev/null; exit 0 ;;
rm) touch "$dir/removed"; rm -f "$dir/state"; exit 0 ;;
stop) exit 0 ;;
info) echo "Debian GNU/Linux 13 (trixie) 6.12.43+deb13-amd64" ;;
network) [ "$1" = inspect ] && echo "172.30.0.1 "; exit 0 ;;
inspect)
  if [ -f "$dir/state" ]; then cat "$dir/state"; exit 0; fi
  echo "Error: No such container: x" >&2; exit 1 ;;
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
  shift
  case " $* " in *" --health "*) echo 2.1.10; exit 0 ;; esac
  prog=${1/#$ctools/$tools}; shift
  exec env -i "${envs[@]}" "$prog" "$@" ;;
run)
  envs=(); maps=(); detach=0; spec=
  while [ $# -gt 0 ]; do
    case "$1" in
      -d) detach=1; shift ;;
      --rm|-i|--init|--read-only) shift ;;
      -e) if [[ "$2" == *=* ]]; then envs+=("$2"); else envs+=("$2=${!2}"); fi; shift 2 ;;
      -v) maps+=("$2"); shift 2 ;;
      --label) [[ "$2" == magpie.spec=* ]] && spec=${2#magpie.spec=}; shift 2 ;;
      -*) shift 2 ;;
      *) break ;;
    esac
  done
  shift # the image
  if [ $detach = 1 ]; then echo "true $spec" > "$dir/state"; echo cafe; exit 0; fi
  out=()
  for e in "${envs[@]}"; do
    for m in "${maps[@]}"; do h=${m%%:*}; rest=${m#*:}; c=${rest%%:*}; e=${e//$c/$h}; done
    out+=("$e")
  done
  shift # Claude Code's container path
  exec env -i "${out[@]}" "$dir/claude" "$@" ;;
*) echo "fake docker: $cmd" >&2; exit 1 ;;
esac
`

// ctrDocker puts ctrDockerScript first on PATH, its tools those of the
// tools folder, and is its folder.
func ctrDocker(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	s := strings.NewReplacer("@DIR@", dir, "@TOOLS@", ToolsDir(), "@CTOOLS@", ctrTools()).Replace(ctrDockerScript)
	testenv.Program(t, filepath.Join(dir, "docker"), s)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	was := HostOK
	HostOK = true
	t.Cleanup(func() { HostOK = was })
	return dir
}

// ctrTools has a Claude Code in the tools folder and this test binary as
// its Linux magpie, which runs the wrapper.
func ctrToolsHere(t *testing.T, version string) {
	t.Helper()
	testenv.Program(t, filepath.Join(ToolsDir(), "claude", "2.1.10", "claude"), "#!/bin/sh\n")
	self, _ := os.Executable()
	p := filepath.Join(ToolsDir(), "bin", version, brand.Name())
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(p)
	if err := os.Symlink(self, p); err != nil {
		t.Fatal(err)
	}
}

// saved makes a saved account's config directory, as provider does.
func saved(t *testing.T, email string) string {
	t.Helper()
	dir := filepath.Join(AccountsDir(), AccountKey(email))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func saveConfig(t *testing.T, c Config) {
	t.Helper()
	if err := Save(c); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(Path()) })
}

// hashOf is the spec label email's container has when made from c now.
func hashOf(t *testing.T, c Config, email string) string {
	t.Helper()
	tg, err := NewTarget(c, filepath.Join(AccountsDir(), AccountKey(email)), "", "1.2.3")
	if err != nil || tg == nil {
		t.Fatalf("%v %v", tg, err)
	}
	if _, err := tg.hostAddr(context.Background()); err != nil {
		t.Fatal(err)
	}
	return tg.Hash()
}

func psLine(email, spec, state string) string {
	key := AccountKey(email)
	return Prefix() + key + "\t" + key + "\t" + spec + "\t" + state
}

func removed(log, name string) bool { return strings.Contains(log, "ARGV rm -f "+name+"\n") }

// The containers follow the accounts: one of an account removed (or handed
// over to Claude Code itself) or turned off goes, unless a run is in it;
// a sign-in's left over an hour goes; a container that isn't one of
// magpie's accounts' is never touched.
func TestCtrReconcileRemovesContainersOfGoneAccounts(t *testing.T) {
	dir := ctrDocker(t)
	ctrToolsHere(t, "1.2.3")
	c := Config{Enabled: true, Accounts: map[string]Spec{
		"kept@x.io": {Enabled: on()}, "gone@x.io": {Enabled: on()}, "off@x.io": {Enabled: off()},
		"busy@x.io": {Enabled: on()}, "leased@x.io": {Enabled: on()}, "asked@x.io": {Enabled: on()},
	}}
	saveConfig(t, c)
	// a run asked for it a moment ago, and takes its room next
	used(Prefix() + AccountKey("asked@x.io"))
	saved(t, "kept@x.io")
	saved(t, "off@x.io")
	leased := filepath.Join(runsDir(), AccountKey("leased@x.io"))
	if err := os.MkdirAll(leased, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leased, ".lease-ab"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old, fresh := signInName(time.Now().Add(-2*time.Hour)), signInName(time.Now())
	ps := strings.Join([]string{
		psLine("kept@x.io", hashOf(t, c, "kept@x.io"), "exited"),
		psLine("gone@x.io", "x", "running"),
		psLine("off@x.io", "x", "running"),
		psLine("busy@x.io", "x", "running"),
		psLine("leased@x.io", "x", "running"),
		psLine("asked@x.io", "x", "running"),
		old + "\t\t\trunning", fresh + "\t\t\trunning",
		"other-claude-0123456789abcdef\t0123456789abcdef\tx\trunning",
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(ps+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	busy := func(name string) bool { return name == Prefix()+AccountKey("busy@x.io") }
	did, err := Reconcile(context.Background(), "1.2.3", busy)
	if err != nil {
		t.Fatal(err)
	}
	log := read(t, filepath.Join(dir, "log"))
	for _, e := range []string{"gone@x.io", "off@x.io"} {
		if !removed(log, Prefix()+AccountKey(e)) {
			t.Errorf("%s's container was kept:\n%s", e, log)
		}
	}
	for _, e := range []string{"kept@x.io", "busy@x.io", "leased@x.io", "asked@x.io"} {
		if removed(log, Prefix()+AccountKey(e)) {
			t.Errorf("%s's container was removed:\n%s", e, log)
		}
	}
	if !removed(log, old) || removed(log, fresh) || removed(log, "other-claude-0123456789abcdef") {
		t.Errorf("sign-ins and others:\n%s", log)
	}
	if len(did) != 3 {
		t.Errorf("said %q", did)
	}
}

// A container made from other settings is made again once idle; one idle
// past idleStopMinutes is stopped; an idle one's /tmp loses what runs left
// there an hour ago, and keeps what is newer.
func TestCtrReconcileRemakesStopsAndSweeps(t *testing.T) {
	dir := ctrDocker(t)
	ctrToolsHere(t, "1.2.3")
	tmp := t.TempDir()
	was := ctrTmp
	ctrTmp = tmp
	t.Cleanup(func() { ctrTmp = was })
	c := Config{Enabled: true, Accounts: map[string]Spec{
		"changed@x.io": {Enabled: on()}, "idle@x.io": {Enabled: on(), IdleStopMinutes: 5}, "swept@x.io": {Enabled: on(), IdleStopMinutes: 5},
	}}
	saveConfig(t, c)
	for e := range c.Accounts {
		saved(t, e)
		t.Cleanup(func() { Forget(Prefix() + AccountKey(e)) })
	}
	lastUsed.Lock()
	if lastUsed.at == nil {
		lastUsed.at = map[string]time.Time{}
	}
	lastUsed.at[Prefix()+AccountKey("idle@x.io")] = time.Now().Add(-6 * time.Minute)
	lastUsed.at[Prefix()+AccountKey("swept@x.io")] = time.Now().Add(-2 * time.Minute)
	lastUsed.Unlock()
	old, newer := filepath.Join(tmp, "claude-1000"), filepath.Join(tmp, "claude-1000-b")
	for _, p := range []string{filepath.Join(old, "tasks", "x.output"), filepath.Join(newer, "y")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-2 * time.Hour)
	for _, p := range []string{old, filepath.Join(old, "tasks"), filepath.Join(old, "tasks", "x.output")} {
		if err := os.Chtimes(p, long, long); err != nil {
			t.Fatal(err)
		}
	}
	ps := strings.Join([]string{
		psLine("changed@x.io", "stale", "running"),
		psLine("idle@x.io", hashOf(t, c, "idle@x.io"), "running"),
		psLine("swept@x.io", hashOf(t, c, "swept@x.io"), "running"),
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(ps+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Reconcile(context.Background(), "1.2.3", func(string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	log := read(t, filepath.Join(dir, "log"))
	changed := Prefix() + AccountKey("changed@x.io")
	if !removed(log, changed) || !strings.Contains(log, "ARGV run -d") || !strings.Contains(log, "--name "+changed+" ") {
		t.Errorf("the changed one wasn't made again:\n%s", log)
	}
	if !strings.Contains(log, "ARGV stop "+Prefix()+AccountKey("idle@x.io")+"\n") {
		t.Errorf("the idle one wasn't stopped:\n%s", log)
	}
	if strings.Contains(log, "ARGV stop "+Prefix()+AccountKey("swept@x.io")) {
		t.Errorf("one used a minute ago was stopped:\n%s", log)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("what a run left an hour ago is still in /tmp")
	}
	if _, err := os.Stat(newer); err != nil {
		t.Errorf("what is newer was swept: %v", err)
	}
}

// A machine that never had claude-containers.json asks docker nothing,
// and one whose file can't be read changes nothing.
func TestCtrReconcileWithoutTheFileAsksNothing(t *testing.T) {
	dir := ctrDocker(t)
	_ = os.Remove(Path())
	if did, err := Reconcile(context.Background(), "1.2.3", func(string) bool { return false }); err != nil || did != nil {
		t.Fatalf("%v %v", did, err)
	}
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(Path()) })
	if _, err := Reconcile(context.Background(), "1.2.3", func(string) bool { return false }); err == nil {
		t.Fatal("an unreadable file was taken as settings")
	}
	if _, err := os.Stat(filepath.Join(dir, "log")); err == nil {
		t.Fatalf("docker was asked:\n%s", read(t, filepath.Join(dir, "log")))
	}
}

// Tools past the two newest are removed, never this magpie's own version,
// and a copy left half-made goes.
func TestCtrReconcileCleansTools(t *testing.T) {
	ctrDocker(t)
	saveConfig(t, Config{})
	// only this test's tools
	if err := os.RemoveAll(ToolsDir()); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"2.1.7", "2.1.8", "2.1.9"} {
		testenv.Program(t, filepath.Join(ToolsDir(), "claude", v, "claude"), "#!/bin/sh\n")
	}
	for _, v := range []string{"0.1.1", "0.1.2", "0.1.3", "0.1.4"} {
		testenv.Program(t, filepath.Join(ToolsDir(), "bin", v, brand.Name()), "#!/bin/sh\n")
	}
	part := filepath.Join(ToolsDir(), "bin", "0.1.4", ".part-1")
	if err := os.WriteFile(part, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	long := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(part, long, long)
	if _, err := Reconcile(context.Background(), "0.1.1", func(string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	have := func(p string) bool { _, err := os.Stat(filepath.Join(ToolsDir(), p)); return err == nil }
	for p, want := range map[string]bool{"claude/2.1.7": false, "claude/2.1.8": true, "claude/2.1.9": true,
		"bin/0.1.1": true, "bin/0.1.2": false, "bin/0.1.3": true, "bin/0.1.4": true, "bin/0.1.4/.part-1": false} {
		if have(p) != want {
			t.Errorf("%s there: %v, want %v", p, have(p), want)
		}
	}
}

// The wrapper says the container's memory from its cgroup, v2's or v1's.
func TestCtrWrapperSaysTheContainersMemory(t *testing.T) {
	self, _ := os.Executable()
	for _, f := range []string{"memory.current", "memory/memory.usage_in_bytes"} {
		root := t.TempDir()
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("123456789\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(self, RunCommand, "--mem", "--cgroup", root).Output()
		if err != nil || strings.TrimSpace(string(out)) != "123456789" {
			t.Fatalf("%s: %q %v", f, out, err)
		}
	}
	if err := exec.Command(self, RunCommand, "--mem", "--cgroup", t.TempDir()).Run(); err == nil {
		t.Fatal("no cgroup said a memory")
	}
	// and the host asks it of the container's magpie
	ctrDocker(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "memory.current"), []byte("4242\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	was := memCgroup
	memCgroup = root
	t.Cleanup(func() { memCgroup = was })
	n, err := Memory(context.Background(), ShimSpec{Name: "c", User: "1000:1000", Helper: self})
	if err != nil || n != 4242 {
		t.Fatalf("%d %v", n, err)
	}
}

// A run's pid in the container is beside its lease while it runs, under
// the id the gateway gave it, and gone once it ends; a link put there is
// not followed.
func TestCtrRunPidBesideTheLease(t *testing.T) {
	fakeDocker(t)
	b := newBox(t)
	cmd := b.shimCmd(t, []string{RunEnv + "=0a1b2c3d4e5f6071"}, b.claude, "hang")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFile(t, filepath.Join(b.out, "started"))
	var pid int
	for end := time.Now().Add(10 * time.Second); pid == 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		pid = RunPID(b.hostRun, "0a1b2c3d4e5f6071")
	}
	if pid <= 0 {
		t.Fatal("no pid beside the lease")
	}
	if _, err := os.Stat(filepath.Join(b.hostRun, ".lease-0a1b2c3d4e5f6071")); err != nil {
		t.Fatalf("the run isn't under the id given: %v", err)
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	if code := exitCode(t, cmd); code != 143 {
		t.Fatalf("exit %d", code)
	}
	if RunPID(b.hostRun, "0a1b2c3d4e5f6071") != 0 {
		t.Fatal("the pid outlived its run")
	}
	secret := filepath.Join(t.TempDir(), "n")
	if err := os.WriteFile(secret, []byte("4321"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(b.hostRun, pidPrefix+"abcd")); err != nil {
		t.Fatal(err)
	}
	if got := RunPID(b.hostRun, "abcd"); got != 0 {
		t.Fatalf("a link was followed: %d", got)
	}
	if got := RunPID(b.hostRun, "../x"); got != 0 {
		t.Fatalf("a bad id: %d", got)
	}
}

// fakeLoginClaude stands in for Claude Code's auth login in the sign-in's
// container: it prints the page to open, reads the code pasted, and
// signs in; "hang" pasted, it waits until the container is removed.
const fakeLoginClaude = `#!/bin/sh
out=@OUT@
printf '%s\n' "$@" > "$out/args"
env > "$out/env"
echo "Opening browser to sign in…"
echo "If the browser didn't open, visit: https://claude.com/cai/oauth/authorize?code=true&state=st"
read -r line
printf '%s\n' "$line" > "$CLAUDE_CONFIG_DIR/.pasted"
case "$line" in
hang) while [ ! -f "@DIR@/removed" ]; do sleep 0.05; done; exit 137 ;;
esac
echo '{"claudeAiOauth":{}}' > "$CLAUDE_CONFIG_DIR/.credentials.json"
echo "Login successful."
`

// loginSpec is a sign-in's container for the tests, from c's defaults.
func loginSpec(t *testing.T, c Config) *LoginSpec {
	t.Helper()
	ctrToolsHere(t, "1.2.3")
	l, err := NewSignIn(c)
	if err != nil || l == nil {
		t.Fatalf("%v %v", l, err)
	}
	if err := l.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	return l
}

// A sign-in runs Claude Code's auth login in a one-off container: made as
// an account's is, removed as it ends, the sign-in's folder its config
// folder, no value on its command line, nothing of this machine's
// (BROWSER) passed in, the pasted code its input.
func TestCtrLoginRunsInAOneOffContainer(t *testing.T) {
	dir := ctrDocker(t)
	out := t.TempDir()
	testenv.Program(t, filepath.Join(dir, "claude"), strings.NewReplacer("@OUT@", out, "@DIR@", dir).Replace(fakeLoginClaude))
	c := Config{Enabled: true, SignIn: "container"}
	if l, err := NewSignIn(Config{Enabled: true}); l != nil || err != nil {
		t.Fatalf("a sign-in in a container unasked: %v %v", l, err)
	}
	l := loginSpec(t, c)
	signin := filepath.Join(AccountsDir(), "signin-1")
	if err := os.MkdirAll(signin, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(signin) })
	self, _ := os.Executable()
	cmd := exec.Command(self, LoginCommand, "--", "auth", "login", "--claudeai")
	cmd.Env = append(os.Environ(), l.EnvValue(), "CLAUDE_CONFIG_DIR="+signin, "BROWSER=/host/browser",
		"HTTPS_PROXY=http://u:pw-secret@10.0.0.9:3128")
	cmd.Dir = signin
	cmd.Stdin = strings.NewReader("the-code#st\n")
	got, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, got)
	}
	if !strings.Contains(string(got), "https://claude.com/cai/oauth/authorize") {
		t.Fatalf("no page to open: %s", got)
	}
	if p := read(t, filepath.Join(signin, ".pasted")); p != "the-code#st\n" {
		t.Fatalf("pasted %q", p)
	}
	if _, err := os.Stat(filepath.Join(signin, ".credentials.json")); err != nil {
		t.Fatal("the sign-in wasn't kept in its folder")
	}
	log := read(t, filepath.Join(dir, "log"))
	runLine := ""
	for _, line := range strings.Split(log, "\n") {
		if strings.HasPrefix(line, "ARGV run ") {
			runLine = line
		}
	}
	for _, want := range []string{" --rm ", " -i ", " --cap-drop ALL ", " --read-only ", " --user 1000:1000 ", " --network " + DefaultNetwork() + " ",
		" -v " + signin + ":/home/dev/.claude:rw ", " -v " + ToolsDir() + ":" + ctrTools() + ":ro ", " -e CLAUDE_CONFIG_DIR ", " -e HTTPS_PROXY ",
		" --label magpie.claude.signin=1 ", " " + l.Claude + " auth login --claudeai"} {
		if !strings.Contains(runLine+" ", want) {
			t.Errorf("no %q in %s", want, runLine)
		}
	}
	if strings.Contains(log, "pw-secret") || strings.Contains(log, "BROWSER") {
		t.Errorf("a value on the command line, or BROWSER passed:\n%s", log)
	}
	env := read(t, filepath.Join(out, "env"))
	if !strings.Contains(env, "CLAUDE_CONFIG_DIR="+signin) || strings.Contains(env, "BROWSER") {
		t.Errorf("the container's env:\n%s", env)
	}
}

// A sign-in canceled (SIGTERM to the login shim) removes its container,
// which a killed docker CLI would leave running.
func TestCtrLoginCanceledRemovesItsContainer(t *testing.T) {
	dir := ctrDocker(t)
	out := t.TempDir()
	testenv.Program(t, filepath.Join(dir, "claude"), strings.NewReplacer("@OUT@", out, "@DIR@", dir).Replace(fakeLoginClaude))
	l := loginSpec(t, Config{Enabled: true, SignIn: "container"})
	signin := filepath.Join(AccountsDir(), "signin-2")
	if err := os.MkdirAll(signin, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(signin) })
	self, _ := os.Executable()
	cmd := exec.Command(self, LoginCommand, "--", "auth", "login", "--claudeai")
	cmd.Env = append(os.Environ(), l.EnvValue(), "CLAUDE_CONFIG_DIR="+signin)
	cmd.Stdin = strings.NewReader("hang\n")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFile(t, filepath.Join(signin, ".pasted"))
	_ = cmd.Process.Signal(syscall.SIGTERM)
	if code := exitCode(t, cmd); code != 143 {
		t.Fatalf("exit %d", code)
	}
	log := read(t, filepath.Join(dir, "log"))
	i := strings.Index(log, "ARGV rm -f "+Prefix()+"signin-")
	if i < 0 {
		t.Fatalf("the container wasn't removed:\n%s", log)
	}
	name := strings.Fields(log[i:])[3]
	if at, ok := signInAt(name); !ok || time.Since(at) > time.Minute {
		t.Fatalf("the sign-in's container %s isn't named by when it was made", name)
	}
	if !strings.Contains(log, "--name "+name+" ") {
		t.Fatalf("removed %s, not the sign-in's container:\n%s", name, log)
	}
}

// A SOCKS proxy is bridged on the containers' gateway address on a Linux
// host, where they reach this computer; with none (rootless docker) it is
// an error, and a loopback proxy is named host.docker.internal.
func TestCtrProxiedBridgesSOCKSOnTheGateway(t *testing.T) {
	env := []string{"ALL_PROXY=socks5://127.0.0.1:1", "PATH=/bin"}
	got, err := Proxied("", env, true, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(got, func(e string) bool { return strings.HasPrefix(e, "ALL_PROXY=") })
	if i < 0 || !strings.HasPrefix(got[i], "ALL_PROXY=http://host.docker.internal:") {
		t.Fatalf("not bridged: %v", got)
	}
	port := strings.TrimPrefix(got[i], "ALL_PROXY=http://host.docker.internal:")
	if _, err := strconv.Atoi(port); err != nil {
		t.Fatalf("port %q", port)
	}
	if _, err := Proxied("", env, true, ""); err == nil || !strings.Contains(err.Error(), "SOCKS") {
		t.Fatalf("no gateway of this computer's: %v", err)
	}
	if got, err := Proxied("", []string{"HTTPS_PROXY=http://10.1.1.1:8080"}, true, ""); err != nil || !slices.Contains(got, "HTTPS_PROXY=http://10.1.1.1:8080") {
		t.Fatalf("an http proxy: %v %v", got, err)
	}
}
