//go:build unix

package claudectr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/yetone/magpie/internal/proc"
)

// nsOf is pid's network namespace when it is another than magpie's and
// pid is this user's: RootlessKit's child, never a process of someone
// else's or one in magpie's own namespace.
func nsOf(pid int) (NetNS, error) {
	fi, err := os.Stat("/proc/" + strconv.Itoa(pid))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if _, e := os.Stat("/proc/self/ns/net"); e != nil {
				return NetNS{}, errNoNS
			}
		}
		return NetNS{}, fmt.Errorf("RootlessKit's process %d: %w", pid, err)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return NetNS{}, fmt.Errorf("process %d, named as RootlessKit's, isn't this user's", pid)
	}
	id, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/ns/net")
	if err != nil {
		return NetNS{}, fmt.Errorf("RootlessKit's network namespace: %w", err)
	}
	if self, err := os.Readlink("/proc/self/ns/net"); err != nil || self == id {
		return NetNS{}, fmt.Errorf("process %d, named as RootlessKit's, is in magpie's own network namespace", pid)
	}
	return NetNS{PID: pid, ID: id}, nil
}

// Listen is a TCP listener on host, a port of the system's choosing: in
// n, made there by a helper started under nsenter (ListenCommand) that
// hands it back on a socket pair, or on this computer's own network for
// the zero NetNS. A socket stays in the namespace it was made in, so the
// listener is served from here and only its own address is open there.
func (n NetNS) Listen(host string) (net.Listener, error) {
	if !n.Rootless() {
		return net.Listen("tcp", net.JoinHostPort(host, "0"))
	}
	if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
		return nil, fmt.Errorf("a listener in RootlessKit's namespace is on one address, not %q", host)
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	syscall.ForkLock.RLock()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fds[0])
		syscall.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, err
	}
	mine, theirs := os.NewFile(uintptr(fds[0]), "listen"), os.NewFile(uintptr(fds[1]), "listen")
	defer mine.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// -U first: the network namespace is RootlessKit's user namespace's,
	// whose root is this user
	// the helper checks it is in n (ID): RootlessKit's pid, read before,
	// may be another process's by now
	cmd := proc.CommandContext(ctx, nsenterPath(), "-U", "--preserve-credentials", "-n", "-t", strconv.Itoa(n.PID), "--", self, ListenCommand, host, n.ID)
	cmd.ExtraFiles = []*os.File{theirs}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = cmd.Start()
	theirs.Close()
	if err != nil {
		return nil, fmt.Errorf("entering RootlessKit's namespace (%s): %w", cmd.Path, err)
	}
	ln, rerr := receiveListener(mine)
	if err := cmd.Wait(); err != nil && rerr == nil {
		rerr = err
	}
	if rerr == nil {
		if a, ok := ln.Addr().(*net.TCPAddr); !ok || !a.IP.Equal(net.ParseIP(host)) {
			rerr = fmt.Errorf("the listener came back on %s", ln.Addr())
		}
	}
	if rerr != nil {
		if ln != nil {
			ln.Close()
		}
		if msg := bytes.TrimSpace(stderr.Bytes()); len(msg) > 0 {
			return nil, fmt.Errorf("a listener on %s in RootlessKit's namespace: %s", host, clip(string(msg)))
		}
		return nil, fmt.Errorf("a listener on %s in RootlessKit's namespace: %w", host, rerr)
	}
	return ln, nil
}

// receiveListener is the listener sent on f (listenHelper's).
func receiveListener(f *os.File) (net.Listener, error) {
	c, err := net.FileConn(f)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return nil, errors.New("not a unix socket")
	}
	_ = uc.SetReadDeadline(time.Now().Add(20 * time.Second))
	buf, oob := make([]byte, 1), make([]byte, syscall.CmsgSpace(4))
	_, oobn, _, _, err := uc.ReadMsgUnix(buf, oob)
	if err != nil {
		return nil, err
	}
	msgs, err := syscall.ParseSocketControlMessage(oob[:oobn])
	if err != nil || len(msgs) != 1 {
		return nil, errors.New("no listener came back")
	}
	fds, err := syscall.ParseUnixRights(&msgs[0])
	if err != nil || len(fds) != 1 {
		for _, fd := range fds {
			syscall.Close(fd)
		}
		return nil, errors.New("no listener came back")
	}
	lf := os.NewFile(uintptr(fds[0]), "listener")
	defer lf.Close()
	ln, err := net.FileListener(lf)
	if err != nil {
		return nil, err
	}
	if _, ok := ln.(*net.TCPListener); !ok {
		ln.Close()
		return nil, errors.New("what came back is no TCP listener")
	}
	return ln, nil
}

// listenHelper is ListenCommand: a listener on args[0], one address and a
// port of the system's choosing, sent on fd 3, once it is in the network
// namespace args[1] names (Linux's /proc link).
func listenHelper(args []string) int {
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, ListenCommand+": an address and a namespace")
		return 2
	}
	if runtime.GOOS == "linux" {
		if here, err := os.Readlink("/proc/self/ns/net"); err != nil || here != args[1] {
			fmt.Fprintf(os.Stderr, "%s: in network namespace %q, not %q (%v)\n", ListenCommand, here, args[1], err)
			return 1
		}
	}
	ip := net.ParseIP(args[0])
	if ip == nil || ip.IsUnspecified() {
		fmt.Fprintf(os.Stderr, "%s: %q is not one address\n", ListenCommand, args[0])
		return 2
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(ip.String(), "0"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", ListenCommand, err)
		return 1
	}
	lf, err := ln.(*net.TCPListener).File()
	ln.Close()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", ListenCommand, err)
		return 1
	}
	c, err := net.FileConn(os.NewFile(3, "back"))
	uc, ok := c.(*net.UnixConn)
	if err != nil || !ok {
		fmt.Fprintln(os.Stderr, ListenCommand+": fd 3 is no unix socket")
		return 1
	}
	if _, _, err := uc.WriteMsgUnix([]byte{0}, syscall.UnixRights(int(lf.Fd())), nil); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", ListenCommand, err)
		return 1
	}
	return 0
}
