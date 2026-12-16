//go:build unix

package claudectr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/testenv"
)

// table stands in for iptables' and ip6tables' filter tables: each a
// chain's rules as iptables -S prints them. After every change it checks
// that a chain INPUT jumps to ends in a DROP: the fence is never open
// while it is being made or mended.
type table struct {
	t      *testing.T
	chains map[string]map[string][]string // by binary, then chain
	cmds   []string
	fail   string // a command starting so fails as a refused iptables does
}

func newTable(t *testing.T) *table {
	tb := &table{t: t, chains: map[string]map[string][]string{}}
	for _, bin := range []string{"iptables", "ip6tables"} {
		tb.chains[bin] = map[string][]string{"INPUT": nil, "FORWARD": nil}
	}
	was, wasBin, wasIface, wasV6, wasBr := iptables, iptablesBin, ifaceHere, ifaceV6, isBridge
	iptables = tb.run
	iptablesBin = func(name string) string { return name }
	ifaceHere = func(string) bool { return true }
	ifaceV6 = func(string) bool { return true }
	isBridge = func(name string) bool { return name != "eth0" }
	t.Cleanup(func() { iptables, iptablesBin, ifaceHere, ifaceV6, isBridge = was, wasBin, wasIface, wasV6, wasBr })
	return tb
}

func (tb *table) run(bin string, args ...string) (string, error) {
	line := bin + " " + strings.Join(args, " ")
	tb.cmds = append(tb.cmds, line)
	if tb.fail != "" && strings.HasPrefix(line, tb.fail) {
		return "", errors.New(bin + ": Permission denied (you must be root)")
	}
	cs := tb.chains[bin]
	if len(args) == 0 {
		return "", errors.New("no command")
	}
	chain := ""
	if len(args) > 1 {
		chain = args[1]
	}
	rules, ok := cs[chain]
	switch args[0] {
	case "-S":
		if len(args) == 1 {
			out := ""
			for c := range cs {
				out += "-N " + c + "\n"
			}
			return out, nil
		}
		if !ok {
			return "", errors.New("iptables: No chain/target/match by that name.")
		}
		out := "-N " + chain + "\n"
		for _, r := range rules {
			out += "-A " + chain + " " + r + "\n"
		}
		return out, nil
	case "-N":
		if ok {
			return "", errors.New("iptables: Chain already exists.")
		}
		cs[chain] = nil
	case "-X":
		if !ok {
			return "", errors.New("iptables: No chain/target/match by that name.")
		}
		for _, r := range cs["INPUT"] {
			if strings.HasSuffix(r, " -j "+chain) {
				return "", errors.New("iptables: Too many links.")
			}
		}
		delete(cs, chain)
	case "-F":
		if !ok {
			return "", errors.New("iptables: No chain/target/match by that name.")
		}
		cs[chain] = nil
	case "-I":
		if !ok {
			return "", errors.New("iptables: No chain/target/match by that name.")
		}
		n, err := strconv.Atoi(args[2])
		if err != nil || n < 1 || n > len(rules)+1 {
			return "", errors.New("iptables: Index of insertion too big.")
		}
		cs[chain] = slices.Insert(rules, n-1, strings.Join(args[3:], " "))
	case "-D":
		if !ok {
			return "", errors.New("iptables: No chain/target/match by that name.")
		}
		if n, err := strconv.Atoi(args[2]); err == nil && len(args) == 3 {
			if n < 1 || n > len(rules) {
				return "", errors.New("iptables: Index of deletion too big.")
			}
			cs[chain] = slices.Delete(rules, n-1, n)
			break
		}
		i := slices.Index(rules, strings.Join(args[2:], " "))
		if i < 0 {
			return "", errors.New("iptables: Bad rule (does a matching rule exist in that chain?).")
		}
		cs[chain] = slices.Delete(rules, i, i+1)
	case "-C":
		if !ok || !slices.Contains(rules, strings.Join(args[2:], " ")) {
			return "", errors.New("iptables: Bad rule (does a matching rule exist in that chain?).")
		}
	default:
		return "", errors.New("unknown " + args[0])
	}
	tb.check(bin)
	return "", nil
}

// check fails the test when INPUT jumps to a chain not ending in a DROP.
func (tb *table) check(bin string) {
	tb.t.Helper()
	cs := tb.chains[bin]
	for _, r := range cs["INPUT"] {
		_, c, ok := strings.Cut(r, " -j ")
		if !ok || !strings.HasPrefix(c, fenceChain) {
			continue
		}
		if rs := cs[c]; len(rs) == 0 || rs[len(rs)-1] != dropRule {
			tb.t.Errorf("%s: INPUT jumps to %s, which doesn't end in a DROP: %q (after %s)", bin, c, rs, tb.cmds[len(tb.cmds)-1])
		}
	}
}

// A network's fence drops whatever comes in on its bridge but the
// listeners it lets through, at their own address and port, in iptables
// and ip6tables, INPUT's first rule jumping to it; it is never open on the
// way, and asking again changes nothing.
func TestCtrFenceDropsAllButItsListeners(t *testing.T) {
	tb := newTable(t)
	// what an earlier sshd rule of the user's would do: accept
	tb.chains["iptables"]["INPUT"] = []string{"-p tcp -m tcp --dport 22 -j ACCEPT"}
	op := FenceOp{Do: "up", Bridge: "br-0123456789ab", Allow: []string{"172.21.0.1:39851", "172.21.0.1:42449"}, Rebuild: true}
	if err := fenceHere(op); err != nil {
		t.Fatal(err)
	}
	chain := fenceChain + "br-0123456789ab"
	want := []string{allowRule("172.21.0.1/32", 42449), allowRule("172.21.0.1/32", 39851), dropRule}
	if got := tb.chains["iptables"][chain]; !slices.Equal(got, want) {
		t.Fatalf("chain %q, want %q", got, want)
	}
	if got := tb.chains["iptables"]["INPUT"]; len(got) != 2 || got[0] != "-i br-0123456789ab -j "+chain {
		t.Fatalf("INPUT %q: the fence isn't its first rule", got)
	}
	// nothing from the bridge is forwarded by this computer
	for _, bin := range []string{"iptables", "ip6tables"} {
		if got := tb.chains[bin]["FORWARD"]; !slices.Equal(got, []string{"-i br-0123456789ab -j DROP"}) {
			t.Fatalf("%s FORWARD %q", bin, got)
		}
	}
	// IPv6 to this computer is dropped too: nothing listens there for it
	if got := tb.chains["ip6tables"][chain]; !slices.Equal(got, []string{dropRule}) || len(tb.chains["ip6tables"]["INPUT"]) != 1 {
		t.Fatalf("ip6tables %q %q", got, tb.chains["ip6tables"]["INPUT"])
	}
	n := len(tb.cmds)
	op.Rebuild = false
	if err := fenceHere(op); err != nil {
		t.Fatal(err)
	}
	for _, c := range tb.cmds[n:] {
		if !strings.Contains(c, " -S ") && !strings.Contains(c, " -C ") {
			t.Errorf("asked again, it changed %s", c)
		}
	}
}

// A fence another program mended (its DROP removed, its jump removed) is
// put back closed; a rebuild drops an earlier magpie's listeners (their
// ports may be another program's by now), and a mend keeps another
// magpie's on the network.
func TestCtrFenceMendedAndRebuiltClosed(t *testing.T) {
	tb := newTable(t)
	chain := fenceChain + "br-0123456789ab"
	stale := allowRule("172.21.0.1/32", 5000)
	tb.chains["iptables"][chain] = []string{stale}
	tb.chains["ip6tables"][chain] = []string{dropRule}
	op := FenceOp{Do: "up", Bridge: "br-0123456789ab", Allow: []string{"172.21.0.1:6000"}}
	if err := fenceHere(op); err != nil {
		t.Fatal(err)
	}
	// no DROP at its end: made again, the stale rule gone
	if got := tb.chains["iptables"][chain]; !slices.Equal(got, []string{allowRule("172.21.0.1/32", 6000), dropRule}) {
		t.Fatalf("chain %q", got)
	}
	other := allowRule("172.21.0.1/32", 7000)
	tb.chains["iptables"][chain] = slices.Insert(tb.chains["iptables"][chain], 0, other)
	tb.chains["iptables"]["INPUT"] = nil
	if err := fenceHere(op); err != nil {
		t.Fatal(err)
	}
	if got := tb.chains["iptables"][chain]; !slices.Contains(got, other) || len(tb.chains["iptables"]["INPUT"]) != 1 {
		t.Fatalf("mended %q, INPUT %q", got, tb.chains["iptables"]["INPUT"])
	}
	op.Rebuild = true
	if err := fenceHere(op); err != nil {
		t.Fatal(err)
	}
	if got := tb.chains["iptables"][chain]; !slices.Equal(got, []string{allowRule("172.21.0.1/32", 6000), dropRule}) {
		t.Fatalf("rebuilt %q", got)
	}
}

// With no iptables, iptables refused, ip6tables missing on a network with
// IPv6, or the bridge in no namespace here (a remote docker), the fence
// is an error: never a network left open.
func TestCtrFenceRefusedIsAnError(t *testing.T) {
	tb := newTable(t)
	op := FenceOp{Do: "up", Bridge: "br-0123456789ab", Allow: []string{"172.21.0.1:6000"}}
	ifaceHere = func(string) bool { return false }
	if err := fenceHere(op); err == nil || !strings.Contains(err.Error(), "isn't in this network namespace") {
		t.Fatalf("no bridge here: %v", err)
	}
	ifaceHere = func(string) bool { return true }
	tb.fail = "iptables -N"
	if err := fenceHere(op); err == nil || !strings.Contains(err.Error(), "Permission denied") || (os.Geteuid() != 0 && !strings.Contains(err.Error(), "CAP_NET_ADMIN")) {
		t.Fatalf("refused: %v", err)
	}
	tb.fail = ""
	iptablesBin = func(name string) string {
		if name == "ip6tables" {
			return ""
		}
		return name
	}
	if err := fenceHere(op); err != nil {
		t.Fatalf("no ip6tables, no IPv6: %v", err)
	}
	op.V6 = true
	if err := fenceHere(op); err == nil || !strings.Contains(err.Error(), "no ip6tables") {
		t.Fatalf("no ip6tables, IPv6: %v", err)
	}
	iptablesBin = func(string) string { return "" }
	if err := fenceHere(op); err == nil || !strings.Contains(err.Error(), "no iptables") {
		t.Fatalf("no iptables: %v", err)
	}
	for _, bad := range []FenceOp{{Do: "up", Bridge: "-j"}, {Do: "up", Bridge: "br-x", Allow: []string{"0.0.0.0"}}, {Do: "open"}} {
		iptablesBin = func(name string) string { return name }
		if err := fenceHere(bad); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
}

// A sweep removes the fences whose bridge is gone, jump and chain, and
// leaves those of networks still there (another magpie's among them).
func TestCtrFenceSweepRemovesTheGone(t *testing.T) {
	tb := newTable(t)
	for _, br := range []string{"br-aaaaaaaaaaaa", "br-bbbbbbbbbbbb"} {
		if err := fenceHere(FenceOp{Do: "up", Bridge: br, Allow: []string{"172.21.0.1:6000"}}); err != nil {
			t.Fatal(err)
		}
	}
	ifaceHere = func(name string) bool { return name == "br-bbbbbbbbbbbb" }
	if err := fenceHere(FenceOp{Do: "sweep"}); err != nil {
		t.Fatal(err)
	}
	for _, bin := range []string{"iptables", "ip6tables"} {
		cs := tb.chains[bin]
		if _, ok := cs[fenceChain+"br-aaaaaaaaaaaa"]; ok {
			t.Errorf("%s: the gone bridge's chain is left", bin)
		}
		if _, ok := cs[fenceChain+"br-bbbbbbbbbbbb"]; !ok {
			t.Errorf("%s: a live bridge's chain was removed", bin)
		}
		if got := cs["INPUT"]; !slices.Equal(got, []string{"-i br-bbbbbbbbbbbb -j " + fenceChain + "br-bbbbbbbbbbbb"}) {
			t.Errorf("%s: INPUT %q", bin, got)
		}
	}
}

// Ensure has the account's network fenced, by its bridge, before the
// container is made; a fence that can't go up is the run's error, and no
// container is made. The callback listener is let through by
// OpenCallback, at the gateway; a network with no fence up opens nothing.
func TestCtrEnsureFencesTheNetworkFirst(t *testing.T) {
	dir := fakeDocker(t)
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "docker.sock"))
	was := HostOK
	HostOK = true
	t.Cleanup(func() { HostOK = was })
	tg := target(t, Config{})
	t.Cleanup(func() { Forget(tg.Name) })
	ops := fenced(t, errors.New("iptables: Permission denied (you must be root)"))
	if err := tg.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "Permission denied") {
		t.Fatalf("Ensure with no fence: %v", err)
	}
	if strings.Contains(read(t, filepath.Join(dir, "log")), "ARGV run ") {
		t.Fatal("the container was made with no fence")
	}
	ops = fenced(t, nil)
	if err := tg.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	all, nses := ops()
	if len(all) == 0 || all[0].Do != "up" || all[0].Bridge != "br-0123456789ab" || !all[0].Rebuild || nses[0].Rootless() {
		t.Fatalf("fence %+v %+v", all, nses)
	}
	tg.Callback = "http://host.docker.internal:4242"
	if err := tg.OpenCallback(); err != nil {
		t.Fatal(err)
	}
	if all, _ := ops(); !opened(all, "172.30.0.1:4242") {
		t.Fatalf("the callback isn't let through: %+v", all)
	}
	tg.Callback = "http://172.17.0.1:4343"
	if err := tg.OpenCallback(); err != nil {
		t.Fatal(err)
	}
	if all, _ := ops(); !opened(all, "172.17.0.1:4343") {
		t.Fatalf("a named callback isn't let through: %+v", all)
	}
	// every run's Ensure mends it, keeping what was let through
	n := len(mustOps(ops))
	if err := tg.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if all := mustOps(ops); len(all) != n+1 || all[n].Rebuild || !slices.Contains(all[n].Allow, "172.30.0.1:4242") {
		t.Fatalf("a run's Ensure: %+v", all[n:])
	}
	if err := OpenFence(NetNS{}, "172.31.9.1", "172.31.9.1:1"); err == nil {
		t.Fatal("a network with no fence up opened")
	}
}

// A sign-in's network is fenced as Prepare has it made.
func TestCtrSignInNetworkFenced(t *testing.T) {
	ctrDocker(t)
	ops := fenced(t, nil)
	l := loginSpec(t, Config{Enabled: true, SignIn: "container"})
	all, _ := ops()
	if l.Gateway != "172.30.0.1" || len(all) == 0 || all[0].Do != "up" || all[0].Bridge != "br-0123456789ab" {
		t.Fatalf("sign-in's fence %+v", all)
	}
}

// In rootless docker the fence is made in RootlessKit's namespaces (user,
// mount, network) by magpie's helper, which checks it is in the one named.
func TestCtrRootlessFenceMadeInTheNamespace(t *testing.T) {
	dir := nsenterHere(t)
	ns := NetNS{PID: 4242, ID: "net:[1]"}
	err := realFirewall(context.Background(), ns, FenceOp{Do: "sweep"})
	self, _ := os.Executable()
	args := strings.Split(strings.TrimSpace(read(t, filepath.Join(dir, "nsenter-args"))), "\n")
	if want := []string{"-U", "--preserve-credentials", "-m", "-n", "-t", "4242", "--", self, FenceCommand, "net:[1]", `{"do":"sweep"}`}; !slices.Equal(args, want) {
		t.Fatalf("nsenter %q, want %q", args, want)
	}
	// the helper, here, is in no namespace named net:[1]
	if err == nil || !strings.Contains(err.Error(), "not \"net:[1]\"") {
		t.Fatalf("the helper in another namespace: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fail"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := realFirewall(context.Background(), ns, FenceOp{Do: "sweep"}); err == nil || !strings.Contains(err.Error(), "Operation not permitted") {
		t.Fatalf("nsenter refused: %v", err)
	}
}

// A network made again while one of its fences is opening waits for that
// open to end: the map never names a new fence while the old one is still
// opening a listener on its bridge, so OpenFence can't return success on a
// bridge the network no longer uses.
func TestCtrOpenFenceWaitsForANetworkMadeAgain(t *testing.T) {
	fenced(t, nil)
	var blocking atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	newSpan := make(chan struct{})
	var openedOnce atomic.Bool
	was := Firewall
	Firewall = func(_ context.Context, _ NetNS, op FenceOp) error {
		switch {
		case op.Bridge == "br-0123456789ab" && blocking.Load() && !openedOnce.Load():
			openedOnce.Store(true)
			close(entered)
			<-release
		case op.Bridge == "br-0123456789ac":
			close(newSpan)
		}
		return nil
	}
	t.Cleanup(func() { Firewall = was })
	if err := fenceNet(context.Background(), NetNS{}, "172.30.0.1", "br-0123456789ab", false); err != nil {
		t.Fatal(err)
	}
	blocking.Store(true)
	opened := make(chan error, 1)
	go func() { opened <- OpenFence(NetNS{}, "172.30.0.1", "172.30.0.1:5000") }()
	<-entered
	replaced := make(chan error, 1)
	go func() { replaced <- fenceNet(context.Background(), NetNS{}, "172.30.0.1", "br-0123456789ac", false) }()
	select {
	case <-newSpan:
		t.Fatal("the network was made again while its fence was opening")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-opened; err != nil {
		t.Fatalf("the open ended in %v", err)
	}
	if err := <-replaced; err != nil {
		t.Fatal(err)
	}
	fences.Lock()
	cur := fences.by[fenceKey(NetNS{}, "172.30.0.1")]
	fences.Unlock()
	if cur == nil || cur.bridge != "br-0123456789ac" {
		t.Fatalf("the map names %+v", cur)
	}
}

// Reconcile sweeps the fences of networks gone, in the daemon's
// namespace.
func TestCtrReconcileSweepsFences(t *testing.T) {
	ctrDocker(t)
	saveConfig(t, Config{Enabled: true})
	ops := fenced(t, nil)
	if _, err := Reconcile(context.Background(), "1.2.3", func(string) bool { return false }, nil); err != nil {
		t.Fatal(err)
	}
	all, _ := ops()
	if !slices.ContainsFunc(all, func(op FenceOp) bool { return op.Do == "sweep" }) {
		t.Fatalf("no sweep: %+v", all)
	}
}

// A proxy listening on the address claude-containers.json's callback
// names, not the gateway, is let through the fence of the network at the
// gateway; with no fence up there, the run is refused.
func TestCtrProxyOnTheCallbackAddressLetThrough(t *testing.T) {
	ops := fenceAt(t, NetNS{}, "172.30.0.1")
	got, err := ProxiedIn("", []string{"PATH=/bin"}, true, "127.0.0.1", NetNS{})
	if err != nil {
		t.Fatal(err)
	}
	if err := OpenProxy(NetNS{}, "172.30.0.1", got); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(got, func(e string) bool { return strings.HasPrefix(e, "HTTPS_PROXY=") })
	if i < 0 {
		t.Fatalf("no proxy: %v", got)
	}
	_, port, _ := strings.Cut(got[i][strings.LastIndex(got[i], "@")+1:], ":")
	// host.docker.internal is the network's gateway, and the fence lets it
	if !opened(mustOps(ops), "172.30.0.1:"+port) {
		t.Fatalf("not let through: %+v", mustOps(ops))
	}
	if err := OpenProxy(NetNS{}, "172.30.9.1", got); err == nil || !strings.Contains(err.Error(), "no fence is up") {
		t.Fatalf("no fence: %v", err)
	}
}

// A network's bridge is the one it names, else br- and its id's first 12,
// as docker's template prints them; one not known is an error, never a
// network left unfenced.
func TestCtrNetworkBridgeName(t *testing.T) {
	dir := t.TempDir()
	testenv.Program(t, filepath.Join(dir, "docker"), "#!/bin/sh\n[ \"$1\" = network ] && cat \""+dir+"/net\"\n")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	id := "0123456789ab" + strings.Repeat("cd", 26)
	for _, c := range []struct{ out, bridge string }{
		{"true 172.21.0.1 \n" + id + " <no value>\n", "br-0123456789ab"},
		{"true 172.21.0.1 fd00::1 \n" + id + " \n", "br-0123456789ab"},
		{"true 172.21.0.1 \n" + id + " magpie0\n", "magpie0"},
		{"true 172.21.0.1 \n<no value>\n", ""},
		{"true 172.21.0.1 \n" + id + " -j\n", ""},
	} {
		if err := os.WriteFile(filepath.Join(dir, "net"), []byte(c.out), 0o600); err != nil {
			t.Fatal(err)
		}
		tg := &Target{Docker: Docker{Via: filepath.Join(dir, "none.sock")}, Network: "magpie-claude-x"}
		n, err := tg.network(context.Background())
		if c.bridge == "" {
			if err == nil {
				t.Errorf("%q: bridge %q, want an error", c.out, n.bridge)
			}
			continue
		}
		if err != nil || n.bridge != c.bridge || n.gw != "172.21.0.1" || n.v6 != strings.Contains(c.out, "fd00") {
			t.Errorf("%q: %+v %v", c.out, n, err)
		}
	}
}

// The helper is handed an interface's name: one that is no bridge (eth0)
// is refused, never fenced.
func TestCtrFenceOnlyABridge(t *testing.T) {
	tb := newTable(t)
	if err := fenceHere(FenceOp{Do: "up", Bridge: "eth0", Rebuild: true}); err == nil || !strings.Contains(err.Error(), "no bridge") {
		t.Fatalf("eth0: %v", err)
	}
	if len(tb.chains["iptables"]["INPUT"]) != 0 {
		t.Fatalf("INPUT %q", tb.chains["iptables"]["INPUT"])
	}
}

// A container whose network can't be fenced is stopped, and the look says
// why: no run may go into one that reaches more.
func TestCtrReconcileStopsWhatItCannotFence(t *testing.T) {
	dir := ctrDocker(t)
	ctrToolsHere(t, "1.2.3")
	forgetUse(t)
	c := Config{Enabled: true, Accounts: map[string]Spec{"a@x.io": {Enabled: on()}}}
	saveConfig(t, c)
	saved(t, "a@x.io")
	t.Cleanup(func() { Forget(Prefix() + AccountKey("a@x.io")) })
	name := Prefix() + AccountKey("a@x.io")
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(psLine("a@x.io", hashOf(t, c, "a@x.io"), "running")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fenced(t, errors.New("iptables: Permission denied (you must be root)"))
	did, err := Reconcile(context.Background(), "1.2.3", func(string) bool { return false }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(did, func(d string) bool { return strings.HasPrefix(d, name+": stopped: its network can't be fenced") }) {
		t.Fatalf("did %q", did)
	}
	if log := read(t, filepath.Join(dir, "log")); !strings.Contains(log, "ARGV stop "+name) {
		t.Fatalf("not stopped:\n%s", log)
	}
}

// A rule another program inserted ahead of the fence (ufw-docker's ACCEPT,
// an ESTABLISHED jump) is displaced: the jump is INPUT's first rule again,
// and one kept twice is kept once.
func TestCtrFenceJumpPutFirstAgain(t *testing.T) {
	tb := newTable(t)
	chain := fenceChain + "br-0123456789ab"
	op := FenceOp{Do: "up", Bridge: "br-0123456789ab", Allow: []string{"172.21.0.1:6000"}, Rebuild: true}
	if err := fenceHere(op); err != nil {
		t.Fatal(err)
	}
	op.Rebuild = false
	tb.chains["iptables"]["INPUT"] = slices.Insert(tb.chains["iptables"]["INPUT"], 0, "-i br-0123456789ab -j ACCEPT")
	if err := fenceHere(op); err != nil {
		t.Fatal(err)
	}
	if got := tb.chains["iptables"]["INPUT"]; len(got) != 2 || got[0] != "-i br-0123456789ab -j "+chain || got[1] != "-i br-0123456789ab -j ACCEPT" {
		t.Fatalf("INPUT %q", got)
	}
	tb.chains["iptables"]["INPUT"] = append(tb.chains["iptables"]["INPUT"], "-i br-0123456789ab -j "+chain)
	if err := fenceHere(op); err != nil {
		t.Fatal(err)
	}
	if got := tb.chains["iptables"]["INPUT"]; slices.Contains(got[1:], "-i br-0123456789ab -j "+chain) {
		t.Fatalf("INPUT %q: the jump twice", got)
	}
}

// An empty chain still jumped to (a flush whose delete failed) is not an
// open bridge: it is put back ending in a DROP.
func TestCtrFenceEmptiedIsClosedAgain(t *testing.T) {
	tb := newTable(t)
	chain := fenceChain + "br-0123456789ab"
	op := FenceOp{Do: "up", Bridge: "br-0123456789ab", Allow: []string{"172.21.0.1:6000"}, Rebuild: true}
	if err := fenceHere(op); err != nil {
		t.Fatal(err)
	}
	tb.chains["iptables"][chain] = nil
	op.Rebuild = false
	if err := fenceHere(op); err != nil {
		t.Fatal(err)
	}
	if got := tb.chains["iptables"][chain]; !slices.Equal(got, []string{allowRule("172.21.0.1/32", 6000), dropRule}) {
		t.Fatalf("chain %q", got)
	}
}

// An ip6tables this kernel can't run is no error for a network whose
// bridge has no IPv6 address (no container sends through it); with IPv6
// on the network or the bridge, it is.
func TestCtrFenceNoIPv6IsFine(t *testing.T) {
	tb := newTable(t)
	ifaceV6 = func(string) bool { return false }
	tb.fail = "ip6tables -N"
	op := FenceOp{Do: "up", Bridge: "br-0123456789ab", Allow: []string{"172.21.0.1:6000"}}
	if err := fenceHere(op); err != nil {
		t.Fatalf("IPv6 nowhere: %v", err)
	}
	if got := tb.chains["iptables"][fenceChain+"br-0123456789ab"]; !slices.Contains(got, dropRule) {
		t.Fatalf("IPv4 %q", got)
	}
	ifaceV6 = func(string) bool { return true }
	if err := fenceHere(op); err == nil {
		t.Fatal("IPv6 on the bridge, ip6tables broken: no error")
	}
}
