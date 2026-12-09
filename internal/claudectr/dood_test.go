//go:build unix

package claudectr

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/testenv"
)

// netDocker stands in for docker as Ensure asks it, with a network that is
// made on `network create` and reads as internal unless dir/outside is
// there; dir/mounts is what inspect of any container says. Each call goes
// to dir/log.
const netDocker = `#!/bin/bash
dir=@DIR@
{ printf 'ARGV'; for a in "$@"; do printf ' %s' "$a"; done; printf '\n'; } >> "$dir/log"
case "$1 $2" in
"network inspect")
  [ -f "$dir/net" ] || { echo "Error: network $5 not found" >&2; exit 1; }
  if [ -f "$dir/outside" ]; then echo "false 172.31.0.1 "; else echo "true 172.31.0.1 "; fi; echo "0123456789abcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd " ;;
"network create") touch "$dir/net" ;;
"inspect --type")
  if [ -f "$dir/mounts" ]; then cat "$dir/mounts"; exit 0; fi
  echo "Error: No such container: x" >&2; exit 1 ;;
info*) echo "Debian GNU/Linux 13 (trixie) 6.12.43+deb13-amd64" ;;
run*) echo cafe ;;
exec*) echo 2.1.10 ;;
esac
`

// targetOf is email's container from c, as target makes a@x.io's.
func targetOf(t *testing.T, c Config, email string) *Target {
	t.Helper()
	tools(t, "1.2.3")
	tg, err := NewTarget(c, filepath.Join(AccountsDir(), AccountKey(email)), filepath.Join(t.TempDir(), "work"), "1.2.3")
	if err != nil || tg == nil {
		t.Fatalf("%v %v", tg, err)
	}
	return tg
}

func netFake(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	testenv.Program(t, filepath.Join(dir, "docker"), strings.ReplaceAll(netDocker, "@DIR@", dir))
	was := HostOK
	HostOK = true
	t.Cleanup(func() { HostOK = was })
	return dir
}

// Each account's container is on a network of its own, made internal: no
// way out but magpie's proxy on its gateway. A network of the name with a
// way out of its own is refused, and no container is made on it.
func TestCtrEachAccountOnItsOwnInternalNetwork(t *testing.T) {
	dir := netFake(t)
	// an account of this test's own: a container's gateway is kept by its
	// name for every later test
	tg := targetOf(t, Config{Enabled: true, Accounts: map[string]Spec{"net@x.io": {Enabled: on()}}}, "net@x.io")
	tg.Docker.CLI = filepath.Join(dir, "docker")
	t.Cleanup(func() { Forget(tg.Name) })
	if want := DefaultNetwork() + "-" + AccountKey("net@x.io"); tg.Network != want {
		t.Fatalf("network %s, want %s", tg.Network, want)
	}
	if err := tg.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	log := read(t, filepath.Join(dir, "log"))
	if !strings.Contains(log, "ARGV network create --driver bridge --internal --opt com.docker.network.bridge.enable_icc=false "+tg.Network+"\n") {
		t.Fatalf("no internal network made:\n%s", log)
	}
	if !strings.Contains(log, " --network "+tg.Network+" ") {
		t.Fatalf("the container isn't on it:\n%s", log)
	}
	other := targetOf(t, Config{Enabled: true, Accounts: map[string]Spec{"b@x.io": {Enabled: on()}}}, "b@x.io")
	if other.Network == tg.Network {
		t.Fatal("two accounts share a network")
	}

	dir2 := netFake(t)
	for _, f := range []string{"net", "outside"} {
		os.WriteFile(filepath.Join(dir2, f), nil, 0o600)
	}
	tg2 := targetOf(t, Config{Enabled: true, Accounts: map[string]Spec{"c@x.io": {Enabled: on()}}}, "c@x.io")
	tg2.Docker.CLI = filepath.Join(dir2, "docker")
	t.Cleanup(func() { Forget(tg2.Name) })
	if err := tg2.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "way out") {
		t.Fatalf("%v", err)
	}
	if strings.Contains(read(t, filepath.Join(dir2, "log")), "ARGV run ") {
		t.Fatal("a container was made on a network with a way out")
	}
}

// fakeSelf makes selfRoot a container's, docker's id id in its mounts.
func fakeSelf(t *testing.T, id string) {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "proc", "self"), 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(root, ".dockerenv"), nil, 0o600)
	if id != "" {
		os.WriteFile(filepath.Join(root, "proc", "self", "mountinfo"),
			[]byte("612 590 254:1 /var/lib/docker/containers/"+id+"/hostname /etc/hostname rw,relatime - ext4 /dev/vda1 rw\n"), 0o600)
	}
	was := selfRoot
	selfRoot = root
	t.Cleanup(func() { selfRoot = was })
}

func mountsJSON(t *testing.T, dir string, ms ...[3]string) {
	t.Helper()
	var out []map[string]string
	for _, m := range ms {
		out = append(out, map[string]string{"Type": m[0], "Source": m[1], "Destination": m[2]})
	}
	b, _ := json.Marshal(out)
	if err := os.WriteFile(filepath.Join(dir, "mounts"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// magpie in a container (docker out of docker): its folders must be
// mounted from the same paths on docker's host, or the accounts'
// containers would mount other folders. Until they are, no container is
// made and enable refuses; with them, or outside a container, it goes on.
func TestCtrDooDNeedsTheFoldersAtTheSamePaths(t *testing.T) {
	home := os.Getenv("HOME")
	cases := []struct {
		what   string
		id     string
		mounts [][3]string
		ok     bool
	}{
		{"its home mounted from the same path", strings.Repeat("1", 64), [][3]string{{"bind", home, home}, {"bind", "/var/run/docker.sock", "/var/run/docker.sock"}}, true},
		{"each folder from the same path", strings.Repeat("2", 64), [][3]string{{"bind", AccountsDir(), AccountsDir()}, {"bind", runsDir(), runsDir()}, {"bind", ToolsDir(), ToolsDir()}}, true},
		{"its home from elsewhere", strings.Repeat("3", 64), [][3]string{{"bind", "/srv/magpie", home}}, false},
		{"its data in a volume", strings.Repeat("4", 64), [][3]string{{"volume", "/var/lib/docker/volumes/m/_data", home}}, false},
		{"the run folders left in the container", strings.Repeat("5", 64), [][3]string{{"bind", AccountsDir(), AccountsDir()}, {"bind", ToolsDir(), ToolsDir()}}, false},
		{"nothing mounted", strings.Repeat("6", 64), nil, false},
		{"an id not found", "", nil, false},
	}
	for _, c := range cases {
		t.Run(c.what, func(t *testing.T) {
			dir := netFake(t)
			fakeSelf(t, c.id)
			mountsJSON(t, dir, c.mounts...)
			cfg := Config{Enabled: true, Docker: Docker{CLI: filepath.Join(dir, "docker")}}
			err := HostReady(context.Background(), cfg)
			if (err == nil) != c.ok {
				t.Fatalf("HostReady: %v", err)
			}
			email := strings.ReplaceAll(c.what, " ", "-") + "@x.io"
			tg := targetOf(t, Config{Enabled: true, Docker: cfg.Docker, Accounts: map[string]Spec{email: {Enabled: on()}}}, email)
			t.Cleanup(func() { Forget(tg.Name) })
			err = tg.Ensure(context.Background())
			made := strings.Contains(read(t, filepath.Join(dir, "log")), "ARGV run ")
			if c.ok && (err != nil || !made) || !c.ok && (err == nil || made) {
				t.Fatalf("Ensure: %v, made %v", err, made)
			}
			if !c.ok && c.id != "" && !strings.Contains(err.Error(), "same path") {
				t.Fatalf("doesn't say what to mount: %v", err)
			}
		})
	}
	// outside a container docker isn't asked about magpie's own
	dir := netFake(t)
	selfWas := selfRoot
	selfRoot = t.TempDir()
	t.Cleanup(func() { selfRoot = selfWas })
	if err := HostReady(context.Background(), Config{Docker: Docker{CLI: filepath.Join(dir, "docker")}}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "log")); len(b) > 0 {
		t.Fatalf("docker asked: %s", b)
	}
}

// The guard lets magpie's own container be looked at (its mounts), and
// no other that isn't the accounts'.
func TestCtrGuardLetsMagpiesOwnContainerBeRead(t *testing.T) {
	d := newFakeDaemon(t)
	self, other := strings.Repeat("7", 64), strings.Repeat("8", 64)
	d.ctrs[self] = map[string]any{"Name": "/magpie", "Mounts": []any{}}
	d.ctrs[other] = map[string]any{"Name": "/web"}
	fakeSelf(t, self)
	g, err := (Docker{Host: "unix://" + d.sock}).guarded(policy{})
	if err != nil {
		t.Fatal(err)
	}
	if got := ask(t, g.Via, "GET", "/containers/"+self+"/json", nil); got != 200 {
		t.Fatalf("its own: %d", got)
	}
	for _, p := range []string{"/containers/" + other + "/json", "/containers/" + self + "/exec", "/containers/" + self + "/start"} {
		method := "GET"
		if !strings.HasSuffix(p, "/json") {
			method = "POST"
		}
		if got := ask(t, g.Via, method, p, map[string]any{}); got != 403 {
			t.Errorf("%s %s: %d", method, p, got)
		}
	}
}
