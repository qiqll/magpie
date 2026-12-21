//go:build unix

package claudectr

import (
	"context"
	"net/url"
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
// each call's arguments to dir/log. ps answers dir/ps; image inspect finds
// the image unless dir/noimage is there; rm and stop are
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
ps)
  # docker ps's Labels is a string: index on it fails as docker's does
  case "$*" in *"index .Labels"*) echo "template: error calling index: cannot index slice/array with type string" >&2; exit 1 ;; esac
  case "$*" in *'.Label "magpie.claude.account"'*'.Label "magpie.spec"'*) ;; *) echo "fake docker: ps format $*" >&2; exit 1 ;; esac
  cat "$dir/ps" 2>/dev/null; exit 0 ;;
rm) touch "$dir/removed"; rm -f "$dir/state"; exit 0 ;;
stop) exit 0 ;;
start) [ -f "$dir/state" ] && sed -i.bak 's/^false /true /' "$dir/state"; exit 0 ;;
image) [ "$1" = inspect ] && [ -f "$dir/noimage" ] && { echo "Error: No such image: x" >&2; exit 1; }; exit 0 ;;
info) echo "Debian GNU/Linux 13 (trixie) 6.12.43+deb13-amd64" ;;
network) [ "$1" = inspect ] && printf 'true 172.30.0.1 \n%s <no value>\n' 0123456789abcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd; exit 0 ;;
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

// forgetUse drops what the test told of the containers' use.
func forgetUse(t *testing.T) {
	t.Cleanup(func() {
		lastUsed.Lock()
		lastUsed.at = nil
		lastUsed.Unlock()
	})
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
// over to Claude Code itself) or turned off goes, unless a run of this
// gateway's is in it or one asked for it a moment ago; a lease in its run
// folder, which its own code can touch, doesn't keep it. A sign-in's left
// over an hour goes; a container that isn't one of magpie's accounts' is
// never touched.
func TestCtrReconcileRemovesContainersOfGoneAccounts(t *testing.T) {
	dir := ctrDocker(t)
	ctrToolsHere(t, "1.2.3")
	forgetUse(t)
	c := Config{Enabled: true, Accounts: map[string]Spec{
		"kept@x.io": {Enabled: on()}, "gone@x.io": {Enabled: on()}, "off@x.io": {Enabled: off()},
		"busy@x.io": {Enabled: on()}, "leased@x.io": {Enabled: on()}, "asked@x.io": {Enabled: on()},
		"gone-leased@x.io": {Enabled: on()},
	}}
	saveConfig(t, c)
	// a run asked for it a moment ago, and takes its room next
	used(Prefix() + AccountKey("asked@x.io"))
	saved(t, "kept@x.io")
	saved(t, "off@x.io")
	saved(t, "leased@x.io")
	for _, e := range []string{"leased@x.io", "gone-leased@x.io"} {
		leased := filepath.Join(runsDir(), AccountKey(e))
		if err := os.MkdirAll(leased, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(leased, ".lease-ab"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old, fresh := signInName(time.Now().Add(-2*time.Hour)), signInName(time.Now())
	ps := strings.Join([]string{
		psLine("kept@x.io", hashOf(t, c, "kept@x.io"), "exited"),
		psLine("gone@x.io", "x", "running"),
		psLine("off@x.io", "x", "running"),
		psLine("busy@x.io", "x", "running"),
		psLine("leased@x.io", "x", "running"),
		psLine("asked@x.io", "x", "running"),
		psLine("gone-leased@x.io", "x", "running"),
		old + "\t\t\trunning", fresh + "\t\t\trunning",
		"other-claude-0123456789abcdef\t0123456789abcdef\tx\trunning",
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(ps+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	busy := func(name string) bool { return name == Prefix()+AccountKey("busy@x.io") }
	did, err := Reconcile(context.Background(), "1.2.3", busy, nil)
	if err != nil {
		t.Fatal(err)
	}
	log := read(t, filepath.Join(dir, "log"))
	for _, e := range []string{"gone@x.io", "off@x.io", "gone-leased@x.io"} {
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
	if len(did) != 4 {
		t.Errorf("said %q", did)
	}
}

// A container made from other settings is made again once idle; one idle
// past idleStopMinutes is stopped; an idle one's /tmp loses what runs left
// there an hour ago, and keeps what is newer.
func TestCtrReconcileRemakesStopsAndSweeps(t *testing.T) {
	dir := ctrDocker(t)
	ctrToolsHere(t, "1.2.3")
	forgetUse(t)
	tmp := t.TempDir()
	was := ctrTmp
	ctrTmp = tmp
	t.Cleanup(func() { ctrTmp = was })
	c := Config{Enabled: true, Defaults: Spec{IdleStopMinutes: 5}, Accounts: map[string]Spec{
		"changed@x.io": {Enabled: on()}, "idle@x.io": {Enabled: on()}, "swept@x.io": {Enabled: on()},
		"never@x.io": {Enabled: on(), IdleStopMinutes: -1}, "ran@x.io": {Enabled: on()},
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
	lastUsed.at[Prefix()+AccountKey("never@x.io")] = time.Now().Add(-time.Hour)
	lastUsed.at[Prefix()+AccountKey("ran@x.io")] = time.Now().Add(-time.Hour)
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
		psLine("never@x.io", hashOf(t, c, "never@x.io"), "running"),
		psLine("ran@x.io", hashOf(t, c, "ran@x.io"), "running"),
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(ps+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// ran@'s run, asked for an hour ago, is still going at this look
	ran := Prefix() + AccountKey("ran@x.io")
	busy := true
	if _, err := Reconcile(context.Background(), "1.2.3", func(n string) bool { return n == ran && busy }, nil); err != nil {
		t.Fatal(err)
	}
	// and has just ended at the next: its idle time counts from the last
	busy = false
	if _, err := Reconcile(context.Background(), "1.2.3", func(string) bool { return false }, nil); err != nil {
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
	for _, e := range []string{"swept@x.io", "never@x.io", "ran@x.io"} {
		if strings.Contains(log, "ARGV stop "+Prefix()+AccountKey(e)) {
			t.Errorf("%s's was stopped:\n%s", e, log)
		}
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("what a run left an hour ago is still in /tmp")
	}
	if _, err := os.Stat(newer); err != nil {
		t.Errorf("what is newer was swept: %v", err)
	}
}

// A container of an account that can serve no run (its sign-in lapsed, or
// marked banned or disabled, or resting after authentication_failed: dead)
// is stopped at the next look, not removed: its folder and the user's
// entry stay, idleStopMinutes as the user set it included, and the next
// run starts it once the account can serve again. One with a run in it is
// left for the next look, and one already stopped is left as it is.
func TestCtrReconcileStopsContainersOfDeadAccounts(t *testing.T) {
	dir := ctrDocker(t)
	ctrToolsHere(t, "1.2.3")
	forgetUse(t)
	c := Config{Enabled: true, Defaults: Spec{IdleStopMinutes: 30}, Accounts: map[string]Spec{
		"lapsed@x.io": {Enabled: on(), IdleStopMinutes: -1}, "banned@x.io": {Enabled: on()}, "disabled@x.io": {Enabled: on()},
		"leased@x.io": {Enabled: on()}, "ok@x.io": {Enabled: on()}, "busy@x.io": {Enabled: on()},
		"exited@x.io": {Enabled: on()},
	}}
	saveConfig(t, c)
	before := read(t, Path())
	for e := range c.Accounts {
		t.Cleanup(func() { Forget(Prefix() + AccountKey(e)) })
	}
	for e := range c.Accounts {
		saved(t, e)
	}
	leased := filepath.Join(runsDir(), AccountKey("leased@x.io"))
	if err := os.MkdirAll(leased, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(leased) })
	if err := os.WriteFile(filepath.Join(leased, ".lease-ab"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ps := strings.Join([]string{
		psLine("lapsed@x.io", hashOf(t, c, "lapsed@x.io"), "running"),
		psLine("banned@x.io", hashOf(t, c, "banned@x.io"), "running"),
		psLine("disabled@x.io", hashOf(t, c, "disabled@x.io"), "running"),
		psLine("leased@x.io", hashOf(t, c, "leased@x.io"), "running"),
		psLine("ok@x.io", hashOf(t, c, "ok@x.io"), "running"),
		psLine("busy@x.io", hashOf(t, c, "busy@x.io"), "running"),
		psLine("exited@x.io", hashOf(t, c, "exited@x.io"), "exited"),
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(ps+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dead := func(e string) bool {
		switch e {
		case "lapsed@x.io", "banned@x.io", "disabled@x.io", "leased@x.io", "busy@x.io", "exited@x.io":
			return true
		}
		return false
	}
	busy := func(name string) bool { return name == Prefix()+AccountKey("busy@x.io") }
	did, err := Reconcile(context.Background(), "1.2.3", busy, dead)
	if err != nil {
		t.Fatal(err)
	}
	log := read(t, filepath.Join(dir, "log"))
	for _, e := range []string{"lapsed@x.io", "banned@x.io", "disabled@x.io"} {
		name := Prefix() + AccountKey(e)
		if !strings.Contains(log, "ARGV stop "+name+"\n") {
			t.Errorf("%s's container wasn't stopped:\n%s", e, log)
		}
		if removed(log, name) {
			t.Errorf("%s's container was removed, not stopped:\n%s", e, log)
		}
	}
	for _, e := range []string{"leased@x.io", "ok@x.io", "busy@x.io", "exited@x.io"} {
		if strings.Contains(log, "ARGV stop "+Prefix()+AccountKey(e)) {
			t.Errorf("%s's container was stopped:\n%s", e, log)
		}
		if removed(log, Prefix()+AccountKey(e)) {
			t.Errorf("%s's container was removed:\n%s", e, log)
		}
	}
	if strings.Contains(log, "ARGV network rm") {
		t.Errorf("a dead account's network was removed:\n%s", log)
	}
	if len(did) != 3 {
		t.Errorf("said %q", did)
	}
	if after := read(t, Path()); after != before {
		t.Errorf("claude-containers.json changed:\n%s\nwas:\n%s", after, before)
	}
	// serving again: a look leaves the stopped containers as they are (no
	// start, no removal), and the account's next run starts its own
	exited := strings.Join([]string{
		psLine("lapsed@x.io", hashOf(t, c, "lapsed@x.io"), "exited"),
		psLine("banned@x.io", hashOf(t, c, "banned@x.io"), "exited"),
		psLine("disabled@x.io", hashOf(t, c, "disabled@x.io"), "exited"),
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(exited+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "log"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	did, err = Reconcile(context.Background(), "1.2.3", func(string) bool { return false }, func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	log = read(t, filepath.Join(dir, "log"))
	for _, e := range []string{"lapsed@x.io", "banned@x.io", "disabled@x.io"} {
		if strings.Contains(log, "ARGV start "+Prefix()+AccountKey(e)) || removed(log, Prefix()+AccountKey(e)) ||
			strings.Contains(log, "ARGV stop "+Prefix()+AccountKey(e)) {
			t.Errorf("%s's stopped container was touched at a look:\n%s", e, log)
		}
	}
	if len(did) != 0 {
		t.Errorf("an account serving again was said %q", did)
	}
	lapsed, err := NewTarget(c, filepath.Join(AccountsDir(), AccountKey("lapsed@x.io")), "", "1.2.3")
	if err != nil || lapsed == nil {
		t.Fatalf("%v %v", lapsed, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state"), []byte("false "+hashOf(t, c, "lapsed@x.io")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := lapsed.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if log = read(t, filepath.Join(dir, "log")); !strings.Contains(log, "ARGV start "+lapsed.Name+"\n") || removed(log, lapsed.Name) {
		t.Errorf("the next run didn't start the stopped container as it was:\n%s", log)
	}
	if after := read(t, Path()); after != before {
		t.Errorf("claude-containers.json changed:\n%s\nwas:\n%s", after, before)
	}
}

// A machine that never had claude-containers.json asks docker nothing,
// and one whose file can't be read changes nothing.
func TestCtrReconcileWithoutTheFileAsksNothing(t *testing.T) {
	dir := ctrDocker(t)
	_ = os.Remove(Path())
	if did, err := Reconcile(context.Background(), "1.2.3", func(string) bool { return false }, nil); err != nil || did != nil {
		t.Fatalf("%v %v", did, err)
	}
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(Path()) })
	if _, err := Reconcile(context.Background(), "1.2.3", func(string) bool { return false }, nil); err == nil {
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
	if _, err := Reconcile(context.Background(), "0.1.1", func(string) bool { return false }, nil); err != nil {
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

// fakeProc is a /proc of a run's session sid (two processes, 10 and 20
// resident pages), and one of another session's.
func fakeProc(t *testing.T, sid int) string {
	t.Helper()
	root := t.TempDir()
	for pid, p := range map[int]struct {
		sess, pages int
		comm        string
	}{sid: {sid, 10, "claude"}, sid + 1: {sid, 20, "a (b) c"}, sid + 2: {sid + 9, 400, "other"}} {
		d := filepath.Join(root, strconv.Itoa(pid))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		stat := strconv.Itoa(pid) + " (" + p.comm + ") S 1 " + strconv.Itoa(p.sess) + " " + strconv.Itoa(p.sess) + " 0 -1 4194304"
		if err := os.WriteFile(filepath.Join(d, "stat"), []byte(stat), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "statm"), []byte("9999 "+strconv.Itoa(p.pages)+" 5 1 0 100 0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "self"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

// The wrapper says what a run's own session holds resident in the
// container (not its cgroup's memory.current, which counts the page cache
// and every other run), and the host asks it of the container's magpie.
func TestCtrWrapperSaysTheRunsMemory(t *testing.T) {
	self, _ := os.Executable()
	pids := t.TempDir()
	if err := os.WriteFile(filepath.Join(pids, "abc.pid"), []byte("500"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := fakeProc(t, 500)
	want := strconv.FormatInt(30*int64(os.Getpagesize()), 10)
	out, err := exec.Command(self, RunCommand, "--rss", "--id", "abc", "--pids", pids, "--proc", root).Output()
	if err != nil || strings.TrimSpace(string(out)) != want {
		t.Fatalf("%q %v, want %s", out, err, want)
	}
	if err := exec.Command(self, RunCommand, "--rss", "--id", "abd", "--pids", pids, "--proc", root).Run(); err == nil {
		t.Fatal("a run not there said a memory")
	}
	ctrDocker(t)
	was := procRoot
	procRoot = root
	t.Cleanup(func() { procRoot = was })
	n, err := RunRSS(context.Background(), ShimSpec{Name: "c", User: "1000:1000", Helper: self, Pids: pids}, "abc")
	if err != nil || strconv.FormatInt(n, 10) != want {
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
	// a run going longer than a stale lease is old keeps its pid; one
	// whose lease is gone doesn't
	long := time.Now().Add(-time.Hour)
	for _, f := range []string{".lease-aa", pidPrefix + "aa", pidPrefix + "bb"} {
		p := filepath.Join(b.hostRun, f)
		if err := os.WriteFile(p, []byte("9"), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, long, long)
	}
	_ = os.Chtimes(filepath.Join(b.hostRun, ".lease-aa"), time.Now(), time.Now())
	(&Target{RunRoot: b.hostRun}).dropStale()
	if RunPID(b.hostRun, "aa") != 9 || RunPID(b.hostRun, "bb") != 0 {
		t.Fatalf("pids after a stale sweep: aa %d, bb %d", RunPID(b.hostRun, "aa"), RunPID(b.hostRun, "bb"))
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
	l, err := NewSignIn(c, Spec{})
	if err != nil || l == nil {
		t.Fatalf("%v %v", l, err)
	}
	if err := l.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	return l
}

// A file that turns the containers on signs a new account in in one,
// whether signIn says "container" or leaves it unset: an account's every
// operation runs in its own docker (T-385). With the feature off the
// sign-in is this machine's, as before, and so it is on a machine that runs
// no container unless signIn asks for one; there a value that is neither is
// an error, never a sign-in on this machine.
func TestCtrNewSignInWithTheFeatureOnOrDefaultsToAContainer(t *testing.T) {
	ctrDocker(t)
	ctrToolsHere(t, "1.2.3")
	for _, c := range []Config{{Enabled: true, SignIn: "container"}, {Enabled: true}} {
		l, err := NewSignIn(c, Spec{})
		if err != nil || l == nil {
			t.Fatalf("signIn %q: %v %v", c.SignIn, l, err)
		}
		if !strings.HasSuffix(l.Network, "-signin") {
			t.Fatalf("signIn %q: network %q", c.SignIn, l.Network)
		}
		if !c.SignInInContainer() {
			t.Fatalf("signIn %q: status doesn't say the sign-in is in a container", c.SignIn)
		}
	}
	if l, err := NewSignIn(Config{SignIn: "container"}, Spec{}); l != nil || err != nil {
		t.Fatalf("the feature off: %v %v", l, err)
	}
	if l, err := NewSignIn(Config{Enabled: true, SignIn: "host"}, Spec{}); l != nil || err == nil {
		t.Fatalf("an unknown signIn: %v %v", l, err)
	}
	for _, c := range []Config{{SignIn: "container"}, {Enabled: true, SignIn: "host"}} {
		if c.SignInInContainer() {
			t.Fatalf("%+v: status says the sign-in is in a container", c)
		}
	}
	was := HostOK
	HostOK = false
	t.Cleanup(func() { HostOK = was })
	for _, s := range []string{"", "host"} {
		if l, err := NewSignIn(Config{Enabled: true, SignIn: s}, Spec{}); l != nil || err != nil {
			t.Fatalf("signIn %q where no container runs: %v %v", s, l, err)
		}
		if (Config{Enabled: true, SignIn: s}).SignInInContainer() {
			t.Fatalf("signIn %q where no container runs: status says one", s)
		}
	}
	if l, err := NewSignIn(Config{Enabled: true, SignIn: "container"}, Spec{}); l != nil || err == nil {
		t.Fatalf("a container asked for where none runs: %v %v", l, err)
	}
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
	for _, want := range []string{" --rm ", " -i ", " --cap-drop ALL ", " --read-only ", " --user 1000:1000 ", " --network " + DefaultNetwork() + "-signin ",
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
	ops := fenceAt(t, NetNS{}, "127.0.0.1")
	env := []string{"ALL_PROXY=socks5://127.0.0.1:1", "PATH=/bin"}
	got, err := Proxied("", env, true, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	// the network's fence lets the containers reach it
	if err := OpenProxy(NetNS{}, "127.0.0.1", got); err != nil {
		t.Fatal(err)
	}
	pu, _ := url.Parse(strings.TrimPrefix(got[slices.IndexFunc(got, func(e string) bool { return strings.HasPrefix(e, "ALL_PROXY=") })], "ALL_PROXY="))
	if pu == nil || !opened(mustOps(ops), "127.0.0.1:"+pu.Port()) {
		t.Fatalf("the proxy isn't let through the fence: %v", got)
	}
	i := slices.IndexFunc(got, func(e string) bool { return strings.HasPrefix(e, "ALL_PROXY=") })
	if i < 0 {
		t.Fatalf("not bridged: %v", got)
	}
	u, err := url.Parse(strings.TrimPrefix(got[i], "ALL_PROXY="))
	if err != nil || u.Hostname() != "host.docker.internal" || u.User == nil {
		t.Fatalf("not bridged with its key: %v", got)
	}
	if _, err := strconv.Atoi(u.Port()); err != nil {
		t.Fatalf("port %q", u.Port())
	}
	// with no gateway of this computer's (rootless docker) no run has a
	// way out, whatever its proxy: the network has none of its own
	for _, env := range [][]string{env, {"HTTPS_PROXY=http://10.1.1.1:8080"}, {"PATH=/bin"}} {
		if _, err := Proxied("", env, true, ""); err == nil || !strings.Contains(err.Error(), "no way out") {
			t.Fatalf("no gateway of this computer's, %v: %v", env, err)
		}
	}
	// an http proxy, or none, is carried by magpie's proxy too
	for _, env := range [][]string{{"HTTPS_PROXY=http://10.1.1.1:8080", "NO_PROXY=10.0.0.0/8"}, {"PATH=/bin"}} {
		got, err := Proxied("", env, true, "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		var proxies []string
		for _, e := range got {
			if k, _, _ := strings.Cut(e, "="); strings.HasSuffix(strings.ToUpper(k), "_PROXY") {
				proxies = append(proxies, e)
			}
		}
		slices.Sort(proxies)
		if len(proxies) != 4 || !strings.HasPrefix(proxies[1], "HTTPS_PROXY=http://u:") || proxies[3] != "NO_PROXY=host.docker.internal" {
			t.Fatalf("%v: %v", env, got)
		}
	}
}

// An account's directory removed (provider's forgetClaudeDir) takes its
// container and network away at once, not at Reconcile's next look (T-387):
// the container is never made again from the removed folder, the run folder
// asks for a look (recheck) for the gateway, and the file keeps the user's
// own entry. With no file, docker is asked nothing.
func TestCtrRemoveAccountRemovesContainerAtOnce(t *testing.T) {
	dir := ctrDocker(t)
	c := Config{Enabled: true, Accounts: map[string]Spec{"gone@x.io": {Enabled: on()}}}
	saveConfig(t, c)
	was := read(t, Path())
	key := AccountKey("gone@x.io")
	name := Prefix() + key
	if err := os.MkdirAll(filepath.Join(runsDir(), key), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(runsDir(), key)) })
	RemoveAccount("Gone@x.io ")
	log := read(t, filepath.Join(dir, "log"))
	if !removed(log, name) {
		t.Errorf("no rm -f %s:\n%s", name, log)
	}
	if !strings.Contains(log, "ARGV network rm "+c.policy().network+"-"+key+"\n") {
		t.Errorf("its network kept:\n%s", log)
	}
	if _, err := os.Stat(filepath.Join(runsDir(), key, recheck)); err != nil {
		t.Errorf("no recheck for the gateway: %v", err)
	}
	if now := read(t, Path()); now != was {
		t.Errorf("the file was changed:\n%s\nwas\n%s", now, was)
	}

	if err := os.Remove(Path()); err != nil {
		t.Fatal(err)
	}
	dir2 := ctrDocker(t)
	RemoveAccount("nobody@x.io")
	if _, err := os.Stat(filepath.Join(dir2, "log")); err == nil {
		t.Errorf("docker asked with no file:\n%s", read(t, filepath.Join(dir2, "log")))
	}
}
