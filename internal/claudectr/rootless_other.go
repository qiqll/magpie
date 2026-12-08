//go:build !unix

package claudectr

import (
	"fmt"
	"net"
	"os"
)

func nsOf(int) (NetNS, error) { return NetNS{}, errNoNS }

// Listen is a TCP listener on host on this computer's own network: no
// namespace of a rootless daemon's is here.
func (n NetNS) Listen(host string) (net.Listener, error) {
	if n.Rootless() {
		return nil, errNoNS
	}
	return net.Listen("tcp", net.JoinHostPort(host, "0"))
}

func listenHelper([]string) int {
	fmt.Fprintln(os.Stderr, ListenCommand+": runs on a Linux host only")
	return 125
}
