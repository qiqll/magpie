//go:build unix

package claudectr

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/testenv"
)

// fakeNsenter stands in for nsenter: it notes its arguments, then runs
// the command after "--" here, in this computer's namespace; with
// dir/fail it fails as nsenter does when it may not enter.
const fakeNsenter = `#!/bin/sh
printf '%s\n' "$@" > @DIR@/nsenter-args
if [ -f @DIR@/fail ]; then echo "nsenter: reassociate to namespace 'ns/user' failed: Operation not permitted" >&2; exit 1; fi
while [ "$1" != "--" ]; do shift; done
shift
exec "$@"
`

// nsenterHere makes nsenter the fake, and is its folder.
func nsenterHere(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	testenv.Program(t, filepath.Join(dir, "nsenter"), strings.ReplaceAll(fakeNsenter, "@DIR@", dir))
	was := nsenter
	nsenter = filepath.Join(dir, "nsenter")
	t.Cleanup(func() { nsenter = was })
	return dir
}

// hereNS is a namespace's ID the fake nsenter's helper is in: this
// process's own on Linux, where the helper checks it.
func hereNS(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "linux" {
		return "net:[4026532999]"
	}
	id, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// A listener in rootless docker's namespace is made there, by magpie's
// helper started under nsenter in RootlessKit's user and network
// namespaces, and handed back to be served from here: connections to it
// come to this process.
func TestRootlessListenerIsMadeInTheNamespace(t *testing.T) {
	dir := nsenterHere(t)
	ns := NetNS{PID: 4242, ID: hereNS(t)}
	ln, err := ns.Listen("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	self, _ := os.Executable()
	args := strings.Split(strings.TrimSpace(read(t, filepath.Join(dir, "nsenter-args"))), "\n")
	if want := []string{"-U", "--preserve-credentials", "-n", "-t", "4242", "--", self, ListenCommand, "127.0.0.1", ns.ID}; !slices.Equal(args, want) {
		t.Fatalf("nsenter %q, want %q", args, want)
	}
	if h, _, _ := net.SplitHostPort(ln.Addr().String()); h != "127.0.0.1" {
		t.Fatalf("listening on %s", ln.Addr())
	}
	go func() {
		if c, err := net.Dial("tcp", ln.Addr().String()); err == nil {
			_, _ = c.Write([]byte("hi"))
			c.Close()
		}
	}()
	c, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(c)
	c.Close()
	if string(b) != "hi" {
		t.Fatalf("read %q", b)
	}
	// every address, or none, is never asked for
	if _, err := ns.Listen("0.0.0.0"); err == nil {
		t.Fatal("a listener on every address in the namespace")
	}
	// nsenter refused says why
	if err := os.WriteFile(filepath.Join(dir, "fail"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.Listen("127.0.0.1"); err == nil || !strings.Contains(err.Error(), "Operation not permitted") {
		t.Fatalf("nsenter refused: %v", err)
	}
	// this computer's own namespace needs no nsenter
	_ = os.Remove(filepath.Join(dir, "nsenter-args"))
	own, err := (NetNS{}).Listen("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	own.Close()
	if _, err := os.Stat(filepath.Join(dir, "nsenter-args")); err == nil {
		t.Fatal("nsenter run for this computer's own namespace")
	}
}

// RootlessKit's namespace is found by the child pid dockerd-rootless.sh
// keeps beside the daemon's socket, and only a process of this user's in
// a namespace other than magpie's is taken for it.
func TestRootlessNamespaceFoundBesideTheSocket(t *testing.T) {
	run := t.TempDir()
	sock := filepath.Join(run, "docker.sock")
	if _, err := rootlessNS(sock); err == nil || !strings.Contains(err.Error(), "beside its socket") {
		t.Fatalf("no state folder: %v", err)
	}
	state := filepath.Join(run, "dockerd-rootless")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "child_pid"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rootlessNS(sock); err == nil || !strings.Contains(err.Error(), "no pid") {
		t.Fatalf("no pid: %v", err)
	}
	// a process in magpie's own namespace is not RootlessKit's
	child := exec.Command("sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	if err := os.WriteFile(filepath.Join(state, "child_pid"), []byte(strconv.Itoa(child.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := rootlessNS(sock)
	switch {
	case runtime.GOOS == "linux" && (err == nil || !strings.Contains(err.Error(), "magpie's own network namespace")):
		t.Fatalf("a process in magpie's namespace: %v", err)
	case runtime.GOOS != "linux" && !errors.Is(err, errNoNS):
		t.Fatalf("no /proc: %v", err)
	}
}

// rootlessDaemon has docker answer as a rootless daemon on a socket of
// the test's own (a daemon apart from every other test's), its namespace
// ns, and is the fake docker's folder.
func rootlessDaemon(t *testing.T, ns NetNS) string {
	t.Helper()
	dir := fakeDocker(t)
	if err := os.WriteFile(filepath.Join(dir, "rootless"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "docker.sock"))
	was, wasOK := rootlessNS, HostOK
	rootlessNS = func(string) (NetNS, error) { return ns, nil }
	HostOK = true
	t.Cleanup(func() { rootlessNS, HostOK = was, wasOK })
	return dir
}

// On rootless docker an account's container runs as uid and gid 0, the
// user magpie runs as, unless the file sets them (any other is a
// subordinate id, which can't write the account's folder); its network's
// namespace is RootlessKit's, and Reconcile's look finds the same
// settings, so the container isn't made again.
func TestRootlessContainerRunsAsTheUser(t *testing.T) {
	ns := NetNS{PID: 4242, ID: "net:[4026532999]"}
	dir := rootlessDaemon(t, ns)
	tg := target(t, Config{})
	self, _ := os.Executable()
	tg.Helper, tg.Claude = self, "/bin/echo"
	t.Cleanup(func() { Forget(tg.Name) })
	if err := tg.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	log := read(t, filepath.Join(dir, "log"))
	for _, want := range []string{"--user 0:0 ", "/home/dev:size=256m,mode=0700,uid=0,gid=0", ctrPids + ":size=1m,mode=0700,uid=0,gid=0", "exec --user 0:0 "} {
		if !strings.Contains(log, want) {
			t.Errorf("no %q:\n%s", want, log)
		}
	}
	if tg.NetNS != ns || tg.ShimSpec().User != "0:0" {
		t.Fatalf("namespace %+v, user %s", tg.NetNS, tg.ShimSpec().User)
	}
	again := target(t, Config{})
	again.ConfigDir, again.RunRoot = tg.ConfigDir, tg.RunRoot
	again.mountList, again.maps = tg.mountList, tg.maps
	if _, err := again.hostAddr(context.Background()); err != nil {
		t.Fatal(err)
	}
	if again.Hash() != tg.Hash() {
		t.Fatal("Reconcile's look finds other settings: the container would be made again every look")
	}

	// a uid the file sets is kept; the gid it leaves is the user's
	uid := 1000
	set := target(t, Config{Enabled: true, Defaults: Spec{UID: &uid}, Accounts: map[string]Spec{"a@x.io": {Enabled: on()}}})
	if _, err := set.hostAddr(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := set.Spec.user(); got != "1000:0" {
		t.Fatalf("the file's uid: %s", got)
	}
}

// On a daemon that isn't rootless nothing changes: the box's uid 1000,
// this computer's own namespace, and RootlessKit's never looked for.
func TestRootfulContainerKeepsItsUser(t *testing.T) {
	fakeDocker(t)
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "docker.sock"))
	was, wasOK := rootlessNS, HostOK
	rootlessNS = func(string) (NetNS, error) { return NetNS{}, errors.New("looked for") }
	HostOK = true
	t.Cleanup(func() { rootlessNS, HostOK = was, wasOK })
	tg := target(t, Config{})
	if _, err := tg.hostAddr(context.Background()); err != nil {
		t.Fatal(err)
	}
	if tg.NetNS.Rootless() || tg.Spec.user() != "1000:1000" {
		t.Fatalf("namespace %+v, user %s", tg.NetNS, tg.Spec.user())
	}
}

// A rootless daemon whose namespace can't be found refuses the run, never
// a run whose callback and proxy no container reaches.
func TestRootlessWithoutItsNamespaceRefuses(t *testing.T) {
	rootlessDaemon(t, NetNS{})
	rootlessNS = func(string) (NetNS, error) { return NetNS{}, errors.New("RootlessKit's namespace isn't found") }
	tg := target(t, Config{})
	t.Cleanup(func() { Forget(tg.Name) })
	if err := tg.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "RootlessKit") {
		t.Fatalf("no namespace: %v", err)
	}
}

// A sign-in's container on rootless docker runs as the user too, and its
// proxy is made in RootlessKit's namespace.
func TestRootlessSignInRunsAsTheUser(t *testing.T) {
	ns := NetNS{PID: 4242, ID: "net:[4026532999]"}
	rootlessDaemon(t, ns)
	l := loginSpec(t, Config{Enabled: true, SignIn: "container"})
	if l.NetNS != ns || l.Spec.user() != "0:0" {
		t.Fatalf("namespace %+v, user %s", l.NetNS, l.Spec.user())
	}
}

// magpie's proxy for a rootless daemon's containers listens in its
// namespace at the gateway address: a bridge apart from one on this
// computer's own address, reached as the listener the helper made.
func TestRootlessProxyListensInTheNamespace(t *testing.T) {
	dir := nsenterHere(t)
	ns := NetNS{PID: 4242, ID: hereNS(t)}
	ops := fenceAt(t, ns, "127.0.0.1")
	got, err := ProxiedIn("", []string{"PATH=/bin"}, true, "127.0.0.1", ns)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, filepath.Join(dir, "nsenter-args")), "-t\n4242\n") {
		t.Fatal("the proxy wasn't made in the namespace")
	}
	i := slices.IndexFunc(got, func(e string) bool { return strings.HasPrefix(e, "HTTPS_PROXY=") })
	u, err := url.Parse(strings.TrimPrefix(got[max(i, 0)], "HTTPS_PROXY="))
	if i < 0 || err != nil || u.User == nil {
		t.Fatalf("not bridged: %v", got)
	}
	// the bridge answers there (here, the helper having run here)
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+u.Port(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	// let through the namespace's fence, not this computer's
	if err := OpenProxy(ns, "127.0.0.1", got); err != nil {
		t.Fatal(err)
	}
	if all, nses := ops(); !opened(all, "127.0.0.1:"+u.Port()) || nses[len(nses)-1] != ns {
		t.Fatalf("the proxy isn't let through the namespace's fence: %+v %+v", all, nses)
	}
	if err := fenceNet(context.Background(), NetNS{}, "127.0.0.1", "br-0123456789ab", false); err != nil {
		t.Fatal(err)
	}
	own, err := Proxied("", []string{"PATH=/bin"}, true, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(own, got[i]) {
		t.Fatal("the namespace's bridge is this computer's own")
	}
}

// The helper makes no listener in a namespace other than the one it was
// sent for: RootlessKit's pid, read before, may be another process's by
// the time nsenter enters it.
func TestRootlessHelperChecksItsNamespace(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("network namespaces are Linux's")
	}
	nsenterHere(t)
	if _, err := (NetNS{PID: 4242, ID: "net:[1]"}).Listen("127.0.0.1"); err == nil || !strings.Contains(err.Error(), "not \"net:[1]\"") {
		t.Fatalf("another namespace: %v", err)
	}
}

// docker info's security options are read as a list: rootless only when
// one of them is name=rootless, not when a word elsewhere says it.
func TestRootlessSaidByTheSecurityOptions(t *testing.T) {
	for out, want := range map[string]bool{
		"Debian GNU/Linux 13 6.12\n[\"name=seccomp,profile=builtin\",\"name=rootless\",\"name=cgroupns\"]": true,
		"Debian GNU/Linux 13 6.12\n[\"name=seccomp,profile=builtin\",\"name=cgroupns\"]":                   false,
		"rootless \"name=rootless\" 6.12\n[\"name=apparmor\"]":                                             false,
		"Debian GNU/Linux 13 6.12":                     false,
		"Debian GNU/Linux 13 6.12\n[\"name=rootless\"": false,
	} {
		if got := rootlessSaid(out); got != want {
			t.Errorf("%q: %v", out, got)
		}
	}
}

// RootlessKit's namespace is looked for beside the daemon the guard is
// in front of: the file's docker host, not DOCKER_HOST's.
func TestRootlessNamespaceOfTheFilesDaemon(t *testing.T) {
	rootlessDaemon(t, NetNS{PID: 4242, ID: "net:[4026532999]"})
	var asked []string
	rootlessNS = func(sock string) (NetNS, error) {
		asked = append(asked, sock)
		return NetNS{PID: 4242, ID: "net:[4026532999]"}, nil
	}
	sock := filepath.Join(t.TempDir(), "run", "docker.sock")
	tg := target(t, Config{Docker: Docker{Host: "unix://" + sock}})
	if _, err := tg.hostAddr(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != sock {
		t.Fatalf("looked beside %v, want the file's %s", asked, sock)
	}
}
