package gateway

// A container's own room, memory and pids (claudectr, Phase 2). An
// account's container is sized by its own memory limit, not this
// machine's: its runs take room there (roomFor), never in claudeRoom, and
// a full container lets go only of its own runs, never another account's.
// A run there holds what the container's cgroup holds, which the shim's
// tree on this machine doesn't show.

import (
	"context"
	"fmt"
	"log"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/claudectr"
	"github.com/yetone/magpie/internal/proc"
)

// ctrRoomOf is what bounds a container's room: how many of its runs its
// memory holds (runsFor), and what says so.
type ctrRoomOf struct {
	name string
	most int
	why  string
}

// ctrRooms are the containers' rooms, by container name.
var ctrRooms sync.Map

// ctrRoomFor is the room of the container spec names, sized by its memory.
func ctrRoomFor(spec claudectr.ShimSpec) *claudeRoomT {
	r, _ := ctrRooms.LoadOrStore(spec.Name, &claudeRoomT{freed: make(chan struct{}), own: &ctrRoomOf{name: spec.Name}})
	room := r.(*claudeRoomT)
	most := runsFor(int64(spec.MemoryMiB) << 20)
	room.mu.Lock()
	room.own.most = most
	room.own.why = fmt.Sprintf("the container %s's %d MiB holds %d", spec.Name, spec.MemoryMiB, most)
	room.mu.Unlock()
	return room
}

// room is where a run of c's takes its place: its container's room, or
// claudeRoom for a run on this machine.
func (c claudeCLI) room() *claudeRoomT {
	if c.ctr == nil {
		return claudeRoom
	}
	return ctrRoomFor(c.ctr.ShimSpec())
}

// ctrSpecOf is the container cmd runs in, from the shim's spec in its
// environment; ok false for a run on this machine.
func ctrSpecOf(cmd *exec.Cmd) (claudectr.ShimSpec, string, bool) {
	if cmd == nil {
		return claudectr.ShimSpec{}, "", false
	}
	var spec, id string
	for _, e := range cmd.Env {
		if v, ok := strings.CutPrefix(e, claudectr.ShimEnv+"="); ok {
			spec = v
		} else if v, ok := strings.CutPrefix(e, claudectr.RunEnv+"="); ok {
			id = v
		}
	}
	if spec == "" {
		return claudectr.ShimSpec{}, "", false
	}
	s, err := claudectr.ParseShimSpec(spec)
	return s, id, err == nil
}

// roomForCmd is the room cmd's run has its place in.
func roomForCmd(cmd *exec.Cmd) *claudeRoomT {
	if spec, _, ok := ctrSpecOf(cmd); ok {
		return ctrRoomFor(spec)
	}
	return claudeRoom
}

// runsMost is how many may run at once in c, and what says so.
func (c *claudeRoomT) runsMost() (int, string) {
	if c.own == nil {
		return claudeRunsMost()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.own.most, c.own.why
}

// holds is whether run has its place in c: a full room lets go of its own
// runs only.
func (c *claudeRoomT) holds(run *subscriptionRun) bool {
	spec, _, ok := ctrSpecOf(run.cmd)
	if c.own == nil {
		return !ok
	}
	return ok && spec.Name == c.own.name
}

// nudgeRooms has every room's waiting asks look again.
func nudgeRooms() {
	claudeRoom.nudge()
	ctrRooms.Range(func(_, r any) bool {
		r.(*claudeRoomT).nudge()
		return true
	})
}

// ctrLive is how many Claude Codes run in the accounts' containers.
func ctrLive() int {
	n := 0
	ctrRooms.Range(func(_, r any) bool {
		room := r.(*claudeRoomT)
		room.mu.Lock()
		n += room.live
		room.mu.Unlock()
		return true
	})
	return n
}

// ctrBusy is whether a Claude Code of this gateway's runs in container
// name: Reconcile leaves such a container as it is.
func ctrBusy(name string) bool {
	r, ok := ctrRooms.Load(name)
	if !ok {
		return false
	}
	room := r.(*claudeRoomT)
	room.mu.Lock()
	defer room.mu.Unlock()
	return room.live > 0
}

// ctrMemoryFor is how long a container's memory read is used again.
const ctrMemoryFor = 5 * time.Second

var ctrMem struct {
	sync.Mutex
	m map[string]ctrMemRead
}

type ctrMemRead struct {
	n  int64
	at time.Time
}

// ctrMemory is what spec's container uses, in bytes (its cgroup's
// memory.current); a var for tests.
var ctrMemory = func(spec claudectr.ShimSpec) (int64, bool) {
	ctrMem.Lock()
	if r, ok := ctrMem.m[spec.Name]; ok && time.Since(r.at) < ctrMemoryFor {
		ctrMem.Unlock()
		return r.n, true
	}
	ctrMem.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	n, err := claudectr.Memory(ctx, spec)
	if err != nil {
		log.Printf("claudectr: %s's memory: %v", spec.Name, err)
		return 0, false
	}
	ctrMem.Lock()
	if ctrMem.m == nil {
		ctrMem.m = map[string]ctrMemRead{}
	}
	ctrMem.m[spec.Name] = ctrMemRead{n, time.Now()}
	ctrMem.Unlock()
	return n, true
}

// ctrRunRSS is what a run holds: for one in a container its container's
// memory in use, every run there counted (the shim's tree on this machine
// is a docker CLI); else claudeRunRSS.
func ctrRunRSS(r *subscriptionRun, t *proc.Tree) (int64, bool) {
	if spec, _, ok := ctrSpecOf(r.cmd); ok {
		return ctrMemory(spec)
	}
	return claudeRunRSS(t)
}

// ctrRunBudget is what a run may hold and be kept: for one in a container,
// three quarters of the container's memory (ctrRunRSS counts all of its
// runs, and the cgroup's OOM killer takes one past the limit), else
// claudeRunBudget.
func ctrRunBudget(r *subscriptionRun) (int64, string) {
	if spec, _, ok := ctrSpecOf(r.cmd); ok && spec.MemoryMiB > 0 {
		return int64(spec.MemoryMiB) << 20 * 3 / 4, fmt.Sprintf("three quarters of its container's %d MiB, every run there counted", spec.MemoryMiB)
	}
	return claudeRunBudget()
}

// ctrRunOf is the container a run is in and its Claude Code's pid there,
// as the wrapper wrote it ("" and 0 for a run on this machine).
func ctrRunOf(r *subscriptionRun) (string, int) {
	spec, id, ok := ctrSpecOf(r.cmd)
	if !ok {
		return "", 0
	}
	return spec.Name, claudectr.RunPID(spec.RunRoot, id)
}

// keepCtrsReconciled has the accounts' containers follow
// claude-containers.json and the saved accounts (claudectr.Reconcile) as
// the gateway starts and every claudectr.ReconcileEvery, until ctx ends.
// A container with a run of this gateway's in it is left for the next
// look. A machine that never had the file asks docker nothing.
func keepCtrsReconciled(ctx context.Context) {
	last := ""
	for {
		did, err := claudectr.Reconcile(ctx, Version, ctrBusy)
		switch {
		case err != nil && err.Error() != last:
			// once a failure, not every look
			log.Printf("claudectr: the containers weren't looked at: %v", err)
			last = err.Error()
		case err == nil:
			last = ""
		}
		for _, d := range did {
			log.Printf("claudectr: %s", d)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(claudectr.ReconcileEvery):
		}
	}
}
