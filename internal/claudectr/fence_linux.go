//go:build linux

package claudectr

import "golang.org/x/sys/unix"

// bridgeHere is whether interface name in this network namespace is a
// Linux bridge, asked over netlink (linkDumpRequest): /sys/class/net's
// "bridge" answers for the network namespace the sysfs mount belongs to,
// not the reader's. Rootless docker's helper runs under nsenter -m -n in
// RootlessKit's namespace, whose /sys is the host's, so a rootless
// network's bridge was refused as no bridge.
func bridgeHere(name string) bool {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return false
	}
	if err := unix.Sendto(fd, linkDumpRequest(), 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return false
	}
	buf := make([]byte, 64*1024)
	for {
		n, _, err := unix.Recvfrom(fd, buf, 0)
		if err != nil || n < nlmsgHeader {
			return false
		}
		found, bridge, done := linkBridge(buf[:n], name)
		if found {
			return bridge
		}
		if done {
			return false
		}
	}
}
