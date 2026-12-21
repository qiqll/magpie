package claudectr

// An account's network is internal: nothing it sends is forwarded past
// this computer. What it sends to this computer, at its gateway address
// or any other of this computer's, is delivered here, so every service
// listening on every address (sshd, a proxy with allow-LAN, another
// magpie) answered a container. The fence closes that: a chain of the
// filter table's INPUT for the network's bridge (and FORWARD, so a NAT
// rule elsewhere can't route it), in the namespace its
// daemon's networks are in (this computer's, or RootlessKit's), lets
// through the callback listener and magpie's proxy alone, at their own
// address and port, and drops everything else that comes in on the
// bridge. A network that can't be fenced runs nothing (Ensure, Prepare
// refuse).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/lazyre"
	"github.com/yetone/magpie/internal/proc"
)

// FenceCommand applies a fence's rules in the namespace it was started in
// (Firewall): run under nsenter, in RootlessKit's namespaces.
const FenceCommand = "claude-ctr-fence"

// fenceChain starts the name of a network's chain; the bridge's name ends
// it (15 at most: 25 of the 28 a chain's name may have).
const fenceChain = "CLAUDECTR-"

// bridgeName is a bridge's name as Linux takes one, never a flag; that it
// is a bridge, not a physical interface, the helper checks (isBridge).
var bridgeName = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,14}$`)

// FenceOp is what Firewall does to one network's fence, or to all.
type FenceOp struct {
	// Do is "up" (the chain made or mended, and the bridge's INPUT jump
	// to it) or "sweep" (every fence whose bridge is gone removed, its
	// jumps and chain; Bridge unread).
	Do     string `json:"do"`
	Bridge string `json:"bridge,omitempty"`
	// Allow is every address and port the containers may reach
	// (callback listener, magpie's proxy), ip:port.
	Allow []string `json:"allow,omitempty"`
	// V6 is whether the network has an IPv6 gateway: ip6tables must
	// fence it too, not only where it is found.
	V6 bool `json:"v6,omitempty"`
	// Rebuild drops every rule the chain had before (a listener of an
	// earlier magpie's, whose port may be another's by now).
	Rebuild bool `json:"rebuild,omitempty"`
}

// Firewall does op in ns: here for this computer's own namespace, else
// in RootlessKit's, by magpie's helper under nsenter (FenceCommand). A
// var for tests.
var Firewall = func(ctx context.Context, ns NetNS, op FenceOp) error {
	if !ns.Rootless() {
		return fenceHere(op)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	b, err := json.Marshal(op)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// -m as well: iptables takes the lock RootlessKit's dockerd takes,
	// in that namespace's /run
	cmd := proc.CommandContext(ctx, nsenterPath(), "-U", "--preserve-credentials", "-m", "-n", "-t", strconv.Itoa(ns.PID), "--", self, FenceCommand, ns.ID, string(b))
	out, err := cmd.CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return errors.New(clip(msg))
		}
		return fmt.Errorf("entering RootlessKit's namespace (%s): %w", cmd.Path, err)
	}
	return nil
}

// fenceHelper is FenceCommand: op (args[1], JSON) done once it is in the
// network namespace args[0] names.
func fenceHelper(args []string) int {
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, FenceCommand+": a namespace and what to do")
		return 2
	}
	if here, err := os.Readlink("/proc/self/ns/net"); err != nil || here != args[0] {
		fmt.Fprintf(os.Stderr, "%s: in network namespace %q, not %q (%v)\n", FenceCommand, here, args[0], err)
		return 1
	}
	var op FenceOp
	if err := json.Unmarshal([]byte(args[1]), &op); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", FenceCommand, err)
		return 2
	}
	if err := fenceHere(op); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// ifaceHere is whether this namespace has an interface of the name; a var
// for tests.
var ifaceHere = func(name string) bool {
	_, err := net.InterfaceByName(name)
	return err == nil
}

// ifaceV6 is whether interface name has an IPv6 address here, from
// /proc/net/if_inet6; a var for tests (true: what a filter can't say).
var ifaceV6 = func(name string) bool {
	b, err := os.ReadFile("/proc/net/if_inet6")
	if err != nil {
		return true
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) >= 6 && f[5] == name {
			return true
		}
	}
	return false
}

// isBridge is whether interface name here is a bridge (a network's, not
// eth0 or lo: the helper is handed the name); a var for tests. The kind
// is asked over netlink (bridgeHere), not by /sys/class/net/<name>/bridge:
// sysfs answers for the network namespace its mount belongs to, so in
// RootlessKit's namespace, where a rootless daemon's helper runs, the
// host's /sys made every rootless bridge no bridge.
var isBridge = bridgeHere

// iptables runs bin (iptables or ip6tables) with args, waiting for the
// table's lock; its output, or what it said as its error. A var for tests.
var iptables = func(bin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := proc.CommandContext(ctx, bin, append([]string{"-w", "5"}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), fmt.Errorf("%s %s: %s", bin, strings.Join(args, " "), clip(msg))
	}
	return stdout.String(), nil
}

// iptablesBin is where name (iptables, ip6tables) is, "" when nowhere: the
// system's own folders, never PATH's (magpie changes this computer's
// firewall as root, and PATH's is whoever's). A var for tests.
var iptablesBin = func(name string) string {
	for _, d := range []string{"/usr/sbin", "/sbin", "/usr/bin", "/bin"} {
		p := d + "/" + name
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// noFirewall is why a network can't be fenced here.
const noFirewall = "the account containers' network can't be fenced off this computer's other services: "

// fenceHere does op in this namespace.
func fenceHere(op FenceOp) error {
	switch op.Do {
	case "up":
		return fenceUpHere(op)
	case "sweep":
		for _, name := range []string{"iptables", "ip6tables"} {
			bin := iptablesBin(name)
			if bin == "" {
				continue
			}
			out, err := iptables(bin, "-S")
			if err != nil {
				continue
			}
			for _, line := range strings.Split(out, "\n") {
				br, ok := strings.CutPrefix(strings.TrimSpace(line), "-N "+fenceChain)
				if ok && bridgeName.MatchString(br) && !ifaceHere(br) {
					fenceDown(bin, br)
				}
			}
		}
		return nil
	}
	return fmt.Errorf("%s: no %q", FenceCommand, op.Do)
}

func fenceUpHere(op FenceOp) error {
	if !bridgeName.MatchString(op.Bridge) {
		return fmt.Errorf("%sno bridge %q", noFirewall, op.Bridge)
	}
	if !ifaceHere(op.Bridge) {
		// a remote daemon's, or one in another namespace than the one
		// fenced: rules here would match nothing
		return fmt.Errorf("%sits bridge %s isn't in this network namespace (a remote docker, or magpie in a container of its own network)", noFirewall, op.Bridge)
	}
	if !isBridge(op.Bridge) {
		return fmt.Errorf("%s%s is no bridge", noFirewall, op.Bridge)
	}
	var v4, v6 []string
	for _, a := range op.Allow {
		ap, err := netip.ParseAddrPort(a)
		if err != nil {
			return fmt.Errorf("%s%q is no address and port", noFirewall, a)
		}
		ip := ap.Addr().Unmap()
		if ip.Is4() {
			v4 = append(v4, allowRule(ip.String()+"/32", ap.Port()))
		} else {
			v6 = append(v6, allowRule(ip.String()+"/128", ap.Port()))
		}
	}
	bin := iptablesBin("iptables")
	if bin == "" {
		return errors.New(noFirewall + "no iptables here (iptables-nft or iptables-legacy)")
	}
	if err := fenceUp(bin, op.Bridge, v4, op.Rebuild); err != nil {
		return fmt.Errorf("%s%w%s", noFirewall, err, privilegeHint())
	}
	bin6 := iptablesBin("ip6tables")
	switch {
	case bin6 != "":
		err6 := fenceUp(bin6, op.Bridge, v6, op.Rebuild)
		if err6 == nil {
			return nil
		}
		if op.V6 || len(v6) > 0 || ifaceV6(op.Bridge) {
			return fmt.Errorf("%s%w%s", noFirewall, err6, privilegeHint())
		}
		// the bridge has no IPv6 address, so no container sends IPv6
		// through it: an ip6tables this kernel can't run filters what
		// cannot come
	case op.V6 || len(v6) > 0:
		return errors.New(noFirewall + "the network has IPv6, and no ip6tables is here")
	}
	return nil
}

// privilegeHint is what a refused iptables needs, for its error: magpie
// not root nor given the capabilities.
func privilegeHint() string {
	if os.Geteuid() == 0 {
		return ""
	}
	return " (magpie changes this computer's firewall: run it as root, or give it CAP_NET_ADMIN and CAP_NET_RAW, e.g. systemd's AmbientCapabilities=CAP_NET_ADMIN CAP_NET_RAW)"
}

// allowRule is the chain's rule for dst:port, as iptables -S prints it.
func allowRule(dst string, port uint16) string {
	return "-d " + dst + " -p tcp -m tcp --dport " + strconv.Itoa(int(port)) + " -j RETURN"
}

const dropRule = "-j DROP"

// fenceUp has bridge's chain in bin's filter table hold allow then a DROP,
// INPUT jump to it for what comes in on bridge (its first rule), and
// FORWARD drop what comes from bridge. Every step leaves
// the chain as closed as it was, or more: the DROP goes in before the
// rules it replaces are removed, and INPUT jumps to the chain only once
// it ends in it. Rules an allow doesn't name are kept unless rebuild
// (another magpie's, on the same network).
func fenceUp(bin, bridge string, allow []string, rebuild bool) error {
	chain := fenceChain + bridge
	rules, err := chainRules(bin, chain)
	if err != nil {
		if _, err := iptables(bin, "-N", chain); err != nil {
			return err
		}
		rules, rebuild = nil, true
	}
	if rebuild || len(rules) == 0 || rules[len(rules)-1] != dropRule {
		if _, err := iptables(bin, "-I", chain, "1", "-j", "DROP"); err != nil {
			return err
		}
		for range rules {
			if _, err := iptables(bin, "-D", chain, "2"); err != nil {
				return err
			}
		}
		rules = []string{dropRule}
	}
	for _, r := range allow {
		if slices.Contains(rules, r) {
			continue
		}
		if _, err := iptables(bin, append([]string{"-I", chain, "1"}, strings.Fields(r)...)...); err != nil {
			return err
		}
	}
	// first, both: an ACCEPT inserted ahead would let the bridge past,
	// and nothing from the bridge is forwarded by this computer (an
	// internal network routes nowhere, and a DNAT elsewhere would route
	// it)
	if err := fenceFirst(bin, "INPUT", bridge, chain); err != nil {
		return err
	}
	return fenceFirst(bin, "FORWARD", bridge, "DROP")
}

// fenceFirst has the rule "-i bridge -j jump" the first of bin's table's
// target, and alone there: an ACCEPT another program inserted ahead of it
// lets the bridge past, so its place is part of the fence.
func fenceFirst(bin, target, bridge, jump string) error {
	out, err := iptables(bin, "-S", target)
	if err != nil {
		return err
	}
	want := "-i " + bridge + " -j " + jump
	var rules []string
	for _, line := range strings.Split(out, "\n") {
		if r, ok := strings.CutPrefix(strings.TrimSpace(line), "-A "+target+" "); ok {
			rules = append(rules, r)
		}
	}
	n := 0
	for _, r := range rules {
		if r == want {
			n++
		}
	}
	if n == 1 && rules[0] == want {
		return nil
	}
	// out, then in at the first: what displaced it let the bridge
	// through already
	for range n {
		if _, err := iptables(bin, "-D", target, "-i", bridge, "-j", jump); err != nil {
			return err
		}
	}
	_, err = iptables(bin, "-I", target, "1", "-i", bridge, "-j", jump)
	return err
}

// chainRules are chain's rules as iptables -S prints them, without the
// "-A chain"; an error when there is no chain.
func chainRules(bin, chain string) ([]string, error) {
	out, err := iptables(bin, "-S", chain)
	if err != nil {
		return nil, err
	}
	var rules []string
	for _, line := range strings.Split(out, "\n") {
		if r, ok := strings.CutPrefix(strings.TrimSpace(line), "-A "+chain+" "); ok {
			rules = append(rules, r)
		}
	}
	return rules, nil
}

// fenceDown removes bridge's INPUT jumps and its chain from bin's table:
// whatever isn't there is not an error.
func fenceDown(bin, bridge string) {
	chain := fenceChain + bridge
	rules := [][2]string{{"INPUT", chain}, {"FORWARD", "DROP"}}
	for _, r := range rules {
		for range 8 {
			if _, err := iptables(bin, "-D", r[0], "-i", bridge, "-j", r[1]); err != nil {
				break
			}
		}
		// flushed only once nothing jumps to it: an empty chain, still
		// jumped to, sits on nothing at all
		if _, err := iptables(bin, "-C", r[0], "-i", bridge, "-j", r[1]); err == nil {
			return
		}
	}
	_, _ = iptables(bin, "-F", chain)
	_, _ = iptables(bin, "-X", chain)
}

// fence is a network's, as this magpie has it up.
type fence struct {
	mu     sync.Mutex
	ns     NetNS
	gw     string
	bridge string
	v6     bool
	allow  []string
	built  bool // rebuilt once by this magpie
}

// fences are the networks' fences up, by namespace and gateway address.
var fences struct {
	sync.Mutex
	by map[string]*fence
}

func fenceKey(ns NetNS, gw string) string { return ns.ID + "\x00" + gw }

// fenceNet has the fence of the network whose bridge is bridge, at
// gateway gw in ns, up and mended: every run's Ensure asks, so a rule
// another program removed is put back before the run starts.
func fenceNet(ctx context.Context, ns NetNS, gw, bridge string, v6 bool) error {
	if gw == "" {
		return errors.New(noFirewall + "it has no IPv4 gateway")
	}
	f := fenceFor(ns, gw, bridge)
	for range 2 {
		f.mu.Lock()
		fences.Lock()
		current := fences.by[fenceKey(ns, gw)]
		fences.Unlock()
		if current != f {
			// the network was made again meanwhile: that fence, its bridge
			// and its listeners
			f.mu.Unlock()
			f = fenceFor(ns, gw, bridge)
			continue
		}
		f.v6 = v6
		err := Firewall(ctx, ns, FenceOp{Do: "up", Bridge: f.bridge, Allow: f.allow, V6: v6, Rebuild: !f.built})
		if err == nil {
			f.built = true
		}
		f.mu.Unlock()
		return err
	}
	return fmt.Errorf("%sthe network at %s was made again while its fence went up: this run asks again", noFirewall, gw)
}

// fenceFor is the fence of the network at gw in ns, made for bridge when
// there is none or the network's bridge changed: the old fence, when it is
// replaced, is waited on first (its mu), so a call still using it finishes
// before the map names another.
func fenceFor(ns NetNS, gw, bridge string) *fence {
	for {
		fences.Lock()
		if fences.by == nil {
			fences.by = map[string]*fence{}
		}
		f := fences.by[fenceKey(ns, gw)]
		if f == nil {
			f = &fence{ns: ns, gw: gw, bridge: bridge}
			fences.by[fenceKey(ns, gw)] = f
			fences.Unlock()
			return f
		}
		if f.bridge == bridge {
			fences.Unlock()
			return f
		}
		fences.Unlock()
		// the bridge changed: the old fence is not used again once the map
		// names another, so wait for any call still on it
		f.mu.Lock()
		fences.Lock()
		if fences.by[fenceKey(ns, gw)] != f {
			fences.Unlock()
			f.mu.Unlock()
			continue
		}
		next := &fence{ns: ns, gw: gw, bridge: bridge}
		fences.by[fenceKey(ns, gw)] = next
		fences.Unlock()
		f.mu.Unlock()
		return next
	}
}

// OpenFence lets the containers of the network at gateway gw in ns reach
// addr (ip:port), a listener of magpie's for them: an error when the
// network has no fence up, so nothing is listened on for a network that
// reaches more. A var for tests.
var OpenFence = func(ns NetNS, gw, addr string) error {
	for range 2 {
		fences.Lock()
		f := fences.by[fenceKey(ns, gw)]
		fences.Unlock()
		if f == nil {
			return fmt.Errorf("%sno fence is up for the network at %s", noFirewall, gw)
		}
		f.mu.Lock()
		fences.Lock()
		current := fences.by[fenceKey(ns, gw)]
		fences.Unlock()
		if current != f {
			// the network was made again meanwhile: that fence, its
			// bridge and its listeners
			f.mu.Unlock()
			continue
		}
		defer f.mu.Unlock()
		if slices.Contains(f.allow, addr) {
			return nil
		}
		allow := append(slices.Clone(f.allow), addr)
		if err := Firewall(context.Background(), ns, FenceOp{Do: "up", Bridge: f.bridge, Allow: allow, V6: f.v6, Rebuild: !f.built}); err != nil {
			return err
		}
		f.allow, f.built = allow, true
		return nil
	}
	return fmt.Errorf("%sthe network at %s was made again while its fence opened: this run asks again", noFirewall, gw)
}

// OpenProxy is OpenFence for magpie's proxy env's names (HTTPS_PROXY), in
// the fence of the network whose gateway is gw: the containers reach it
// there. A var for tests.
var OpenProxy = func(ns NetNS, gw string, env []string) error {
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "HTTPS_PROXY="); ok {
			u, err := url.Parse(v)
			if err != nil || u.Port() == "" {
				return fmt.Errorf("%smagpie's proxy %q has no port", noFirewall, u.Redacted())
			}
			// the containers reach the gateway as host.docker.internal
			host := u.Hostname()
			if host == "host.docker.internal" {
				host = gw
			}
			return OpenFence(ns, gw, net.JoinHostPort(host, u.Port()))
		}
	}
	return errors.New(noFirewall + "magpie's proxy has no address")
}

// sweepFences removes, in ns, every fence whose bridge is gone (a network
// removed: Reconcile's, disable's, or by hand). What is kept of them here
// is left: a network made again has another bridge, whose fence takes its
// place (fenceNet), and every run opens its listeners again (OpenFence).
func sweepFences(ctx context.Context, ns NetNS) error {
	return Firewall(ctx, ns, FenceOp{Do: "sweep"})
}

// OpenCallback is OpenFence for t's callback listener (Callback): at the
// network's gateway when the containers reach it as host.docker.internal,
// else at the address claude-containers.json names.
func (t *Target) OpenCallback() error {
	u, err := url.Parse(t.Callback)
	if err != nil || u.Port() == "" {
		return fmt.Errorf("%sthe callback %q has no port", noFirewall, t.Callback)
	}
	host := u.Hostname()
	if host == "host.docker.internal" {
		host = t.Gateway
	}
	return OpenFence(t.NetNS, t.Gateway, net.JoinHostPort(host, u.Port()))
}
