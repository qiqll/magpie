package claudectr

// Rootless docker (the owner's platform) runs its daemon, and every
// network it makes, in RootlessKit's own network namespace: an account's
// internal network reaches its gateway address there, which is none of
// this computer's. So the containers' callback listener and magpie's
// proxy are made in that namespace, at that address (NetNS.Listen), and
// served from here: the network stays internal, and nothing listens on
// this computer's own addresses for them.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ListenCommand makes a listener in the namespace it was started in and
// hands it back on fd 3 (NetNS.Listen): run under nsenter, in
// RootlessKit's network namespace.
const ListenCommand = "claude-ctr-listen"

// NetNS is where a docker daemon's networks are: RootlessKit's network
// namespace for a rootless daemon, entered by its child's pid, ID naming
// it (its /proc ns link); the zero NetNS is this computer's own.
type NetNS struct {
	PID int    `json:"-"`
	ID  string `json:"-"`
}

// Rootless is whether n is a rootless daemon's namespace.
func (n NetNS) Rootless() bool { return n.PID != 0 }

// nsenter is the program a listener is made in another namespace by,
// found by nsenterPath when ""; a var for tests.
var nsenter = ""

// nsenterPath is util-linux's nsenter where the system keeps it, before
// PATH's: it is handed the socket a listener comes back on.
func nsenterPath() string {
	if nsenter != "" {
		return nsenter
	}
	for _, p := range []string{"/usr/bin/nsenter", "/bin/nsenter", "/usr/sbin/nsenter", "/sbin/nsenter"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "nsenter"
}

// rootlessNS is the network namespace of the rootless daemon behind
// socket sock: RootlessKit's child, whose pid dockerd-rootless.sh's state
// folder beside the socket holds (dockerd-rootless/child_pid), a process
// of this user's in a namespace other than magpie's. A var for tests.
var rootlessNS = func(sock string) (NetNS, error) {
	f := filepath.Join(filepath.Dir(sock), "dockerd-rootless", "child_pid")
	b, err := os.ReadFile(f)
	if err != nil {
		return NetNS{}, fmt.Errorf("docker is rootless, and RootlessKit's namespace, where its networks are, isn't found beside its socket (%w): the containers' callback and magpie's proxy can only be made there", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return NetNS{}, fmt.Errorf("docker is rootless, and %s holds no pid", f)
	}
	return nsOf(pid)
}

// errNoNS is nsOf's on a system with no /proc namespaces.
var errNoNS = errors.New("network namespaces are Linux's")
