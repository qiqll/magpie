//go:build unix

package claudectr

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/brand"
	"github.com/yetone/magpie/internal/testenv"
)

func on() *bool  { v := true; return &v }
func off() *bool { v := false; return &v }

// An account runs in a container only when the file turns the feature on
// and the account's own entry with it; the user's own account never.
func TestConfigForTurnsOnByAccount(t *testing.T) {
	dir := func(email string) string { return filepath.Join("/x", "claude-accounts", AccountKey(email)) }
	c := Config{Enabled: true, Accounts: map[string]Spec{
		"a@x.io": {Enabled: on(), CPUs: 2, Env: map[string]string{"TZ": "America/Los_Angeles"}},
		"b@x.io": {Enabled: off()},
		"c@x.io": {Hostname: "c-dev"},
	}}
	s, email, ok := c.For(dir("A@x.io "))
	if !ok || email != "a@x.io" || s.CPUs != 2 || s.MemoryMiB != 1024 || s.Env["TZ"] != "America/Los_Angeles" || s.Env["SHELL"] != "/bin/bash" {
		t.Fatalf("a: %v %q %+v", ok, email, s)
	}
	for _, e := range []string{"b@x.io", "c@x.io", "d@x.io"} {
		if _, _, ok := c.For(dir(e)); ok {
			t.Errorf("%s runs in a container", e)
		}
	}
	if _, _, ok := c.For(""); ok {
		t.Error("the user's own account runs in a container")
	}
	c.Enabled = false
	if _, _, ok := c.For(dir("a@x.io")); ok {
		t.Error("an account runs in a container with the feature off")
	}
}

// A file that can't be parsed is an error, never "no container": the
// account's runs are refused, not started on this machine.
func TestConfigUnreadableIsAnError(t *testing.T) {
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(Path()) })
	if _, err := Load(); err == nil {
		t.Fatal("no error")
	}
}

func TestSpecCheck(t *testing.T) {
	bad := []Spec{
		{User: "Root;"}, {Hostname: "-x"}, {Home: "home"}, {WorkDir: "/tmp/w"}, {WorkDir: "/home/dev/.claude/w"},
		{Env: map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "x"}}, {Env: map[string]string{"A B": "x"}}, {Home: "/home/dev/../x"},
	}
	for _, b := range bad {
		if err := builtin().over(b).check(); err == nil {
			t.Errorf("%+v passed", b)
		}
	}
	if err := builtin().check(); err != nil {
		t.Fatal(err)
	}
	if err := builtin().over(Spec{Env: map[string]string{"GH_TOKEN": "x"}}).check(); err == nil {
		t.Error("a secret in the container's env passed")
	}
	for _, bad := range [][2]string{{"-v=/:/h", "n"}, {"img:1", "--x"}, {"img:1", "host"}, {"img:1", "none"}} {
		if err := (Config{}).checkShared(bad[0], bad[1]); err == nil {
			t.Errorf("%v passed", bad)
		}
	}
}

// tools puts a Claude Code and a Linux magpie in the tools folder.
func tools(t *testing.T, version string) {
	t.Helper()
	for _, p := range []string{filepath.Join(ToolsDir(), "claude", "2.1.9", "claude"), filepath.Join(ToolsDir(), "claude", "2.1.10", "claude"),
		filepath.Join(ToolsDir(), "bin", version, brand.Name())} {
		testenv.Program(t, p, "#!/bin/sh\n")
	}
}

func target(t *testing.T, c Config) *Target {
	t.Helper()
	tools(t, "1.2.3")
	if c.Accounts == nil {
		c.Enabled, c.Accounts = true, map[string]Spec{"a@x.io": {Enabled: on()}}
	}
	cfg := filepath.Join(t.TempDir(), "claude-accounts", AccountKey("a@x.io"))
	work := filepath.Join(t.TempDir(), "magpie-claude-work")
	tg, err := NewTarget(c, cfg, work, "1.2.3")
	if err != nil || tg == nil {
		t.Fatalf("%v %v", tg, err)
	}
	return tg
}

// The container is made with nothing of the account's secrets, hardened,
// and its folders at paths that name neither magpie nor this machine.
func TestCreateArgs(t *testing.T) {
	tg := target(t, Config{})
	if tg.Claude != "/opt/"+brand.Name()+"/claude/2.1.10/claude" {
		t.Fatalf("claude %s: not the newest", tg.Claude)
	}
	args := strings.Join(tg.createArgs(), " ")
	for _, want := range []string{"--pull never", "--init", "--cap-drop ALL", "--security-opt no-new-privileges", "--read-only",
		"--user 1000:1000", "--pids-limit 512", "--memory 1024m", "--hostname devbox",
		"-v " + tg.ConfigDir + ":/home/dev/.claude:rw", "-v " + tg.RunRoot + ":" + ctrRunRoot + ":rw", "-v " + tg.Tools + ":/opt/" + brand.Name() + ":ro",
		"-e SHELL=/bin/bash", "-e HOME=/home/dev", "--label magpie.claude.account=" + tg.Account, "sleep infinity"} {
		if !strings.Contains(args, want) {
			t.Errorf("no %q in %s", want, args)
		}
	}
	if strings.Contains(args, "OAUTH") || strings.Contains(args, tg.HostWork) {
		t.Errorf("%s", args)
	}
	if got := tg.Map(filepath.Join(tg.HostWork)); got != "/home/dev/work" {
		t.Errorf("work maps to %s", got)
	}
	if got := tg.Map(filepath.Join(tg.ConfigDir, "projects", "x")); got != "/home/dev/.claude/projects/x" {
		t.Errorf("config maps to %s", got)
	}
	if got := tg.Map("/elsewhere"); got != "/elsewhere" {
		t.Errorf("an unmapped path became %s", got)
	}
}

// A missing tools folder is the run's error, said with the command that
// fills it.
func TestNewTargetWithoutTools(t *testing.T) {
	c := Config{Enabled: true, Accounts: map[string]Spec{"a@x.io": {Enabled: on()}}}
	_, err := NewTarget(c, filepath.Join(t.TempDir(), AccountKey("a@x.io")), "", "9.9.9")
	if err == nil || !strings.Contains(err.Error(), "tools update") {
		t.Fatalf("%v", err)
	}
}

// Ensure makes the container once, for runs that find none at the same
// time, then asks nothing for a while.
func TestEnsureMakesTheContainerOnce(t *testing.T) {
	dir := fakeDocker(t)
	was := HostOK
	HostOK = true
	t.Cleanup(func() { HostOK = was })
	tg := target(t, Config{})
	self, _ := os.Executable()
	tg.Helper, tg.Claude = self, "/bin/echo"
	t.Cleanup(func() { Forget(tg.Name) })
	errs := make(chan error, 2)
	for range 2 {
		go func() { errs <- tg.Ensure(context.Background()) }()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if err := tg.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	log := read(t, filepath.Join(dir, "log"))
	if n := strings.Count(log, "ARGV run "); n != 1 {
		t.Fatalf("made %d times:\n%s", n, log)
	}
	if n := strings.Count(log, "--health"); n != 1 {
		t.Fatalf("asked %d times:\n%s", n, log)
	}
	if tg.Gateway != "172.30.0.1" || (tg.AddHost != "172.30.0.1" && tg.AddHost != "host-gateway") {
		t.Fatalf("gateway %q, add-host %q", tg.Gateway, tg.AddHost)
	}
}

// A container that can't be made is the run's error, which says how to
// build the image.
func TestEnsureFailsWithoutTheImage(t *testing.T) {
	dir := fakeDocker(t)
	if err := os.WriteFile(filepath.Join(dir, "run-fails"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	was := HostOK
	HostOK = true
	t.Cleanup(func() { HostOK = was })
	tg := target(t, Config{})
	tg.Image = "img:1"
	err := tg.Ensure(context.Background())
	if err == nil || !strings.Contains(err.Error(), "image build") {
		t.Fatalf("%v", err)
	}
}

// Docker Desktop, on any host: refused, its containers reaching the
// gateway without a key; and a daemon over TCP without TLS.
func TestEnsureRefusesDockerDesktop(t *testing.T) {
	dir := fakeDocker(t)
	if err := os.WriteFile(filepath.Join(dir, "desktop"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	was := HostOK
	HostOK = true
	t.Cleanup(func() { HostOK = was })
	tg := target(t, Config{})
	tg.Docker.CLI = filepath.Join(dir, "docker") // a key of its own among the daemons known
	if err := tg.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "Docker Desktop") {
		t.Fatalf("%v", err)
	}
	if strings.Contains(read(t, filepath.Join(dir, "log")), "ARGV run ") {
		t.Fatal("a container was made")
	}
	tg.Docker = Docker{Host: "tcp://10.0.0.9:2375"}
	t.Setenv("DOCKER_TLS_VERIFY", "")
	if err := tg.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "without TLS") {
		t.Fatalf("%v", err)
	}
}

// Not a Linux host: refused, before docker is asked anything.
func TestEnsureRefusedOffLinux(t *testing.T) {
	dir := fakeDocker(t)
	was := HostOK
	HostOK = false
	t.Cleanup(func() { HostOK = was })
	tg := target(t, Config{})
	if err := tg.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "Linux host") {
		t.Fatalf("%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "log")); err == nil {
		t.Fatal("docker was asked")
	}
}

func TestRewriteJSON(t *testing.T) {
	ms := []Map{{Host: "/h/run", Ctr: "/var/tmp/run"}}
	got := rewriteJSON(`{"a":["/h/run/r1/cb","/h/run","/h/running"]}`, ms)
	if got != `{"a":["/var/tmp/run/r1/cb","/var/tmp/run","/h/running"]}` {
		t.Fatal(got)
	}
	if got := mapOr(ms, "/h/running"); got != "/h/running" {
		t.Fatal(got)
	}
	// a host path the container hasn't is left out, not passed as it is
	names, cli := split([]string{"CLAUDE_X=/h/run/y", "HOME=/Users/me", "TERM_PROGRAM=x", "https_proxy=http://h:1", "CLAUDE_CODE_TMPDIR=/Users/me/tmp", "SSH_AUTH_SOCK=/tmp/a"}, ms)
	if !slices.Equal(names, []string{"CLAUDE_X", "https_proxy"}) || !slices.Contains(cli, "CLAUDE_X=/var/tmp/run/y") || !slices.Contains(cli, "HOME=/Users/me") ||
		!slices.Contains(cli, "SSH_AUTH_SOCK=/tmp/a") || slices.Contains(cli, "TERM_PROGRAM=x") {
		t.Fatalf("%v %v", names, cli)
	}
}

// The health check fails on a folder the container's user can't write,
// saying what to set on rootless docker.
func TestHealthNeedsWritableFolders(t *testing.T) {
	ok, ro := t.TempDir(), t.TempDir()
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	if code := checkHealth([]string{ok, "--", "/bin/sh", "-c", "exit 0"}); code != 0 {
		t.Fatalf("a writable folder: %d", code)
	}
	if os.Getuid() == 0 {
		t.Skip("root writes anywhere")
	}
	if code := checkHealth([]string{ok, ro, "--", "/bin/sh", "-c", "exit 0"}); code == 0 {
		t.Fatal("a read-only folder passed")
	}
	if code := checkHealth([]string{ok, "--", "/bin/sh", "-c", "exit 3"}); code != 3 {
		t.Fatalf("a failing command: %d", code)
	}
}

// A run whose docker exec fails as docker does (the container removed
// under a gateway that last found it healthy) has the next Ensure ask the
// container again instead of trusting its answer for a minute.
func TestDockerFailureAsksTheContainerAgain(t *testing.T) {
	dir := fakeDocker(t)
	was := HostOK
	HostOK = true
	t.Cleanup(func() { HostOK = was })
	tg := target(t, Config{})
	self, _ := os.Executable()
	tg.Helper, tg.Claude = self, "/bin/echo"
	t.Cleanup(func() { Forget(tg.Name) })
	if err := tg.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	spec := tg.ShimSpec()
	spec.Helper = filepath.Join(t.TempDir(), "gone")
	b, _ := json.Marshal(spec)
	cmd := exec.Command(self, ExecCommand, "--", tg.Claude)
	cmd.Env = append(os.Environ(), ShimEnv+"="+string(b))
	if err := cmd.Run(); err == nil {
		t.Fatal("a run with no helper passed")
	}
	if err := tg.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(read(t, filepath.Join(dir, "log")), "--health"); n != 2 {
		t.Fatalf("health asked %d times, want again after the failed exec", n)
	}
}
