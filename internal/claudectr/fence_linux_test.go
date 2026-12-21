//go:build linux

package claudectr

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// bridgeHere reads links over netlink: it refuses loopback and a name
// that isn't there, and for every link here says what the kernel's kind
// is (a host with a bridge, docker's or one of the tests', checks one).
func TestCtrBridgeHereOverNetlink(t *testing.T) {
	if bridgeHere("lo") {
		t.Fatal("lo is no bridge")
	}
	if bridgeHere("no-such-interface") {
		t.Fatal("a name that isn't there is no bridge")
	}
	ifs, err := net.Interfaces()
	if err != nil {
		t.Skip(err)
	}
	for _, i := range ifs {
		_, serr := os.Stat("/sys/class/net/" + i.Name + "/bridge")
		if want, got := serr == nil, bridgeHere(i.Name); got != want {
			t.Errorf("%s: bridgeHere %v, /sys says %v", i.Name, got, want)
		}
	}
}

// netnsHelperEnv marks the child a sign-in fence's helper is in: it makes
// a network namespace of its own, where /sys/class/net is still the one
// it started in, as RootlessKit's namespace has the host's.
const netnsHelperEnv = "MAGPIE_CTR_NETNS_HELPER"

// A network namespace entered the way rootless docker's helper enters
// RootlessKit's: sysfs still shows the namespace it came from, so
// /sys/class/net/<name>/bridge says no bridge while the link is one.
// bridgeHere reads the link over netlink and says so (T-326 rootless).
func TestCtrBridgeHereInAnotherNetNS(t *testing.T) {
	if os.Getenv(netnsHelperEnv) == "1" {
		// a namespace is entered by the thread that unshares, so the
		// goroutine stays on it (another thread is still in the one it
		// came from)
		runtime.LockOSThread()
		bad, skip := bridgeInNewNetNS()
		if skip != "" {
			fmt.Println("netns-check:", skip)
			os.Exit(2)
		}
		if bad != "" {
			fmt.Println(bad)
			os.Exit(1)
		}
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCtrBridgeHereInAnotherNetNS$")
	cmd.Env = append(os.Environ(), netnsHelperEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		return
	}
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 2 {
		t.Skipf("no network namespace of its own here: %s", strings.TrimSpace(string(out)))
	}
	t.Fatalf("in another network namespace: %v\n%s", err, out)
}

// bridgeInNewNetNS makes a bridge in a network namespace of this
// process's own: bad says what guarantee failed, skip that the check
// can't run here (no namespace of its own; or sysfs shows the bridge
// there too, so the check proves nothing).
func bridgeInNewNetNS() (bad, skip string) {
	uid, gid := os.Getuid(), os.Getgid()
	if err := unix.Unshare(unix.CLONE_NEWNET); err != nil {
		// unprivileged: a user namespace of its own first, root in it
		if err := unix.Unshare(unix.CLONE_NEWUSER | unix.CLONE_NEWNET); err != nil {
			return "", "unshare: " + err.Error()
		}
		_ = os.WriteFile("/proc/self/setgroups", []byte("deny"), 0)
		if err := os.WriteFile("/proc/self/uid_map", []byte(fmt.Sprintf("0 %d 1\n", uid)), 0); err != nil {
			return "", "uid_map: " + err.Error()
		}
		if err := os.WriteFile("/proc/self/gid_map", []byte(fmt.Sprintf("0 %d 1\n", gid)), 0); err != nil {
			return "", "gid_map: " + err.Error()
		}
	}
	const name = "br-ctrtest0"
	if err := addBridge(name); err != nil {
		return "", "bridge " + name + ": " + err.Error()
	}
	if _, err := os.Stat("/sys/class/net/" + name + "/bridge"); err == nil {
		return "", "/sys/class/net shows " + name + " here too, so the check proves nothing here"
	}
	if !bridgeHere(name) {
		return "bridgeHere said " + name + " is no bridge, in the namespace that made it", ""
	}
	return "", ""
}

// addBridge makes a link name of kind bridge in this network namespace
// (RTM_NEWLINK), and is its error until the kernel's acknowledgement.
func addBridge(name string) error {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	const (
		nlmFRequest = 0x1
		nlmFAck     = 0x4
		nlmFExcl    = 0x200
		nlmFCreate  = 0x400
	)
	info := nlattr(iflaInfoKind, append([]byte("bridge"), 0))
	attrs := append(nlattr(iflaIfname, append([]byte(name), 0)), nlattr(iflaLinkinfo, info)...)
	b := make([]byte, nlmsgHeader+ifinfomsgSize)
	binary.NativeEndian.PutUint32(b[0:4], uint32(len(b)+len(attrs)))
	binary.NativeEndian.PutUint16(b[4:6], rtmNewLink)
	binary.NativeEndian.PutUint16(b[6:8], nlmFRequest|nlmFAck|nlmFExcl|nlmFCreate)
	b = append(b, attrs...)
	if err := unix.Sendto(fd, b, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	buf := make([]byte, 8192)
	n, _, err := unix.Recvfrom(fd, buf, 0)
	if err != nil {
		return err
	}
	if n < nlmsgHeader+4 || binary.NativeEndian.Uint16(buf[4:6]) != nlmsgError {
		return fmt.Errorf("no error message came back")
	}
	if code := int32(binary.NativeEndian.Uint32(buf[nlmsgHeader : nlmsgHeader+4])); code != 0 {
		return unix.Errno(-code)
	}
	return nil
}
