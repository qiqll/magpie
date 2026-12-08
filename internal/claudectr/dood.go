package claudectr

// magpie itself in a container, talking to its host's docker (docker out
// of docker): a folder magpie mounts in an account's container is named by
// magpie's own path, which the daemon reads as a path of its host. Unless
// magpie's container has each of its folders mounted from the same path
// on the host, the account's container would get another folder (an empty
// one docker makes, or the host's own), so the containers are refused
// until it has.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/lazyre"
)

// selfRoot is where this computer's files are read from to tell whether
// magpie runs in a container; a var for tests.
var selfRoot = "/"

var (
	// a container's hostname, hosts and resolv.conf are mounted from
	// docker's folder of it, named by its id
	mountedID = lazyre.New(`/containers/([0-9a-f]{64})/(?:hostname|hosts|resolv\.conf) `)
	cgroupID  = lazyre.New(`docker[-/]([0-9a-f]{64})`)
)

// selfContainer is the id of the docker container magpie runs in, and
// whether it runs in a container at all: one whose id isn't found is ""
// and true.
func selfContainer() (string, bool) {
	in := false
	for _, f := range []string{".dockerenv", "run/.containerenv"} {
		if _, err := os.Stat(filepath.Join(selfRoot, f)); err == nil {
			in = true
		}
	}
	b, _ := os.ReadFile(filepath.Join(selfRoot, "proc/self/mountinfo"))
	if m := mountedID.FindStringSubmatch(string(b)); m != nil {
		return m[1], true
	}
	b, _ = os.ReadFile(filepath.Join(selfRoot, "proc/self/cgroup"))
	if m := cgroupID.FindStringSubmatch(string(b)); m != nil {
		return m[1], true
	}
	return "", in
}

// selfID is the docker container magpie runs in, "" for none known; the
// guard lets its mounts be read. Read once for each selfRoot: it doesn't
// change while magpie runs.
func selfID() string {
	selfSeen.Lock()
	defer selfSeen.Unlock()
	if selfSeen.root != selfRoot {
		selfSeen.id, _ = selfContainer()
		selfSeen.root = selfRoot
	}
	return selfSeen.id
}

var selfSeen struct {
	sync.Mutex
	root, id string
}

// hostFolders are the folders an account's container mounts from: the
// accounts', their run folders and the tools.
func hostFolders() []string { return []string{AccountsDir(), runsDir(), ToolsDir()} }

var doodChecked sync.Map // by guard: magpie's mounts found fit

// doodOK is nil unless magpie runs in a container whose folders the
// docker host doesn't see at the same paths: each of hostFolders must be
// in a bind mount from the same path. A container whose id isn't found,
// or that d's daemon doesn't know (another docker's), is refused too.
func doodOK(ctx context.Context, d Docker) error {
	id, in := selfContainer()
	if !in {
		return nil
	}
	if _, ok := doodChecked.Load(d.Via + "\x00" + id); ok {
		return nil
	}
	if id == "" {
		return errors.New("magpie runs in a container whose id it can't find, so it can't tell whether docker sees its folders where it does: the accounts' containers are made on docker's host, by its paths")
	}
	out, err := d.out(ctx, "inspect", "--type", "container", "-f", "{{json .Mounts}}", id)
	if err != nil {
		return fmt.Errorf("magpie runs in container %s, which this docker doesn't know (%v): the accounts' containers would be made by another docker than the one magpie's folders are on", id[:12], err)
	}
	var mounts []struct{ Type, Source, Destination string }
	if err := json.Unmarshal([]byte(out), &mounts); err != nil {
		return fmt.Errorf("magpie's container %s: its mounts: %w", id[:12], err)
	}
	var missing []string
	for _, p := range hostFolders() {
		if !sameOnHost(mounts, p) {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		var flags []string
		for _, p := range missing {
			flags = append(flags, "-v "+p+":"+p)
		}
		return fmt.Errorf("magpie runs in a container (%s), and docker makes the accounts' containers on its host, which doesn't see %s where magpie does: mount each from the same path on the host (%s)", id[:12], strings.Join(missing, ", "), strings.Join(flags, " "))
	}
	doodChecked.Store(d.Via+"\x00"+id, true)
	return nil
}

// sameOnHost is whether p, in magpie's container, is in a bind mount from
// the same path on the host: the mount nearest p holds it, and its source
// is its destination.
func sameOnHost(mounts []struct{ Type, Source, Destination string }, p string) bool {
	best := -1
	for i, m := range mounts {
		d := filepath.Clean(m.Destination)
		if (p == d || strings.HasPrefix(p, d+"/") || d == "/") && (best < 0 || len(d) > len(filepath.Clean(mounts[best].Destination))) {
			best = i
		}
	}
	if best < 0 {
		return false
	}
	m := mounts[best]
	return m.Type == "bind" && filepath.Clean(m.Source) == filepath.Clean(m.Destination)
}

// HostReady is nil when the accounts' containers can be made from this
// magpie: not in a container, or in one whose folders docker's host sees
// at the same paths (doodOK). For `magpie claude-ctr enable`, so an
// account isn't turned on where it can't run.
func HostReady(ctx context.Context, c Config) error {
	if _, in := selfContainer(); !in {
		return nil
	}
	d, err := c.Docker.guarded(policy{})
	if err != nil {
		return err
	}
	return doodOK(ctx, d)
}
