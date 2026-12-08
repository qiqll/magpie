package gateway

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/claudectr"
	"github.com/yetone/magpie/internal/proc"
	"github.com/yetone/magpie/internal/provider"
)

// ctrCmd is a run's command in the container spec names, as the bridge
// makes one: the shim's spec and the run's id in its environment.
func ctrCmd(spec claudectr.ShimSpec, id string) *exec.Cmd {
	b, _ := json.Marshal(spec)
	cmd := exec.Command("true")
	cmd.Env = []string{"PATH=/bin", claudectr.ShimEnv + "=" + string(b), claudectr.RunEnv + "=" + id}
	return cmd
}

func ctrSpec(name string, mib int) claudectr.ShimSpec {
	return claudectr.ShimSpec{Name: name, User: "1000:1000", Helper: "/opt/x/magpie", RunRoot: "/nowhere", Pids: "/run/runs", Every: 2000, TTL: 15000, MemoryMiB: mib}
}

// idleRun is a run kept for its next turn on b at key, in cmd.
func idleRun(t *testing.T, b *subscriptionBridge, key string, cmd *exec.Cmd) *subscriptionRun {
	t.Helper()
	r := &subscriptionRun{bridge: b, token: randomToken(), cmd: cmd, pending: map[string]chan mcpToolResult{}, idleKey: key, idleAt: time.Now().Add(-time.Hour), started: time.Now()}
	b.mu.Lock()
	b.idle[key] = r
	b.mu.Unlock()
	t.Cleanup(func() {
		b.mu.Lock()
		delete(b.idle, key)
		b.mu.Unlock()
	})
	return r
}

func endWhy(r *subscriptionRun) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.endWhy
}

// A container's runs have their place in its own room, sized by its
// memory: a full container lets go of its own idle run for a new one,
// never another account's, nor one on this machine; and this machine's
// full room never lets go of a container's run.
func TestCtrRoomFullLetsGoOfItsOwnRunsOnly(t *testing.T) {
	freshRoom(t, 1)
	a, other := ctrSpec("magpie-claude-room-a-"+randomToken()[:6], 384), ctrSpec("magpie-claude-room-b-"+randomToken()[:6], 384)
	b := newSubscriptionBridge()
	t.Cleanup(func() { bridges.Delete(b) })
	runA := idleRun(t, b, "a", ctrCmd(a, "aa"))
	runB := idleRun(t, b, "b", ctrCmd(other, "bb"))
	room := roomForCmd(ctrCmd(a, "x"))
	if room == claudeRoom || room != roomForCmd(ctrCmd(a, "y")) || room == roomForCmd(ctrCmd(other, "x")) {
		t.Fatal("a container's runs don't share one room of its own")
	}
	if most, why := room.runsMost(); most != 1 || !strings.Contains(why, "384 MiB") {
		t.Fatalf("most %d (%s): 384 MiB holds one", most, why)
	}
	// this machine's room full: it lets go of none of the containers' runs
	hostRelease, err := claudeRoom.take(context.Background(), "a host run")
	if err != nil {
		t.Fatal(err)
	}
	defer hostRelease(false)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	if _, err := claudeRoom.take(ctx, "another host run"); err == nil {
		t.Fatal("room on this machine past its bound")
	}
	cancel()
	if endWhy(runA) != "" || endWhy(runB) != "" {
		t.Fatalf("this machine's room let a container's run go: %q %q", endWhy(runA), endWhy(runB))
	}
	// a's room has room, then is full: its own idle run goes for the next
	first, err := room.take(context.Background(), "a's first")
	if err != nil {
		t.Fatal(err)
	}
	defer first(false)
	ctx, cancel = context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, _ = room.take(ctx, "a's second")
	if !strings.Contains(endWhy(runA), "make room") {
		t.Fatalf("a's own idle run wasn't let go: %q", endWhy(runA))
	}
	if endWhy(runB) != "" {
		t.Fatalf("another account's run was let go for a's room: %q", endWhy(runB))
	}
	b.mu.Lock()
	_, stillB := b.idle["b"]
	b.mu.Unlock()
	if !stillB {
		t.Fatal("another account's idle run left")
	}
	if !ctrBusy(a.Name) || ctrBusy(other.Name) {
		t.Fatal("busy is not by the container's room")
	}
}

// A turn on an account in a container takes its place in the container's
// room, not this machine's, and frees it as it ends.
func TestCtrTurnTakesTheContainersRoom(t *testing.T) {
	tg, _ := ctrBox(t)
	freshRoom(t, 1)
	// reverted, a run would wait this long on this machine's room, and fail
	wasWait := claudeRoomWait
	claudeRoomWait = 2 * time.Second
	t.Cleanup(func() { claudeRoomWait = wasWait })
	hold, err := claudeRoom.take(context.Background(), "this machine full")
	if err != nil {
		t.Fatal(err)
	}
	defer hold(false)
	s := New()
	t.Cleanup(s.subscription.abortAll)
	p := provider.Provider{ID: "claude", Account: &provider.Account{Agent: "claude", User: "u"}}
	body := `{"model":"claude-sonnet-5","max_tokens":100,"messages":[{"role":"user","content":"hi"}]}`
	var u Usage
	if code, msg := s.serveClaudeSubscription(httptest.NewRecorder(), httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body)), provider.Anthropic, p, "claude-sonnet-5", []byte(body), &u); code != 200 {
		t.Fatalf("a run in a container waited on this machine's room: %d %s", code, msg)
	}
	if _, ok := ctrRooms.Load(tg.Name); !ok {
		t.Fatal("the run took no place in its container's room")
	}
	s.subscription.abortAll()
	for end := time.Now().Add(10 * time.Second); ctrBusy(tg.Name); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the container's room wasn't freed as its run ended")
		}
	}
	if err := askClaude(context.Background(), tg.ConfigDir, "haiku"); err != nil {
		t.Fatalf("a one-off in a container waited on this machine's room: %v", err)
	}
}

// A run in a container holds what its own processes there hold, asked by
// its id, and is let go past half its container's memory (three quarters
// waiting on tool calls); a run on this machine is judged as before.
func TestCtrRunMemoryIsItsOwnInTheContainer(t *testing.T) {
	spec := ctrSpec("magpie-claude-mem-"+randomToken()[:6], 1024)
	var held int64
	was := ctrRunMemory
	ctrRunMemory = func(s claudectr.ShimSpec, id string) (int64, bool) {
		if s.Name != spec.Name || id != "cc" {
			t.Errorf("asked %s's run %s", s.Name, id)
		}
		return held, true
	}
	t.Cleanup(func() { ctrRunMemory = was })
	wasRSS := claudeRunRSS
	claudeRunRSS = func(*proc.Tree) (int64, bool) { return 1 << 20, true }
	t.Cleanup(func() { claudeRunRSS = wasRSS })
	run := &subscriptionRun{cmd: ctrCmd(spec, "cc"), tree: &proc.Tree{}, model: "m"}
	held = 400 << 20
	if why, over := run.oversized(2); over {
		t.Fatalf("400 of 1024 MiB let go: %s", why)
	}
	held = 600 << 20
	if why, over := run.oversized(2); !over || !strings.Contains(why, "1024 MiB") {
		t.Fatalf("600 of 1024 MiB kept after its turn: %v %s", over, why)
	}
	if _, over := run.oversized(3); over {
		t.Fatal("600 of 1024 MiB let go while it waits on tool calls")
	}
	held = 800 << 20
	if _, over := run.oversized(3); !over {
		t.Fatal("800 of 1024 MiB kept while it waits on tool calls")
	}
	host := &subscriptionRun{cmd: exec.Command("true"), tree: &proc.Tree{}, model: "m"}
	if _, over := host.oversized(2); over {
		t.Fatal("a run on this machine was judged by a container's memory")
	}
	if n, ok := ctrRunRSS(run, nil); !ok || n != held {
		t.Fatalf("rss %d", n)
	}
}

// The list of runs names a run's container and its Claude Code's pid
// there, as the wrapper wrote it beside the run's lease.
func TestCtrRunsListTheContainersPid(t *testing.T) {
	root := t.TempDir()
	spec := ctrSpec("magpie-claude-pid-"+randomToken()[:6], 1024)
	spec.RunRoot = root
	if err := os.WriteFile(filepath.Join(root, ".pid-0a1b2c"), []byte("57"), 0o600); err != nil {
		t.Fatal(err)
	}
	was := ctrRunMemory
	ctrRunMemory = func(claudectr.ShimSpec, string) (int64, bool) { return 3 << 20, true }
	t.Cleanup(func() { ctrRunMemory = was })
	b := newSubscriptionBridge()
	t.Cleanup(func() { bridges.Delete(b) })
	r := &subscriptionRun{bridge: b, token: "tok-pid", cmd: ctrCmd(spec, "0a1b2c"), tree: &proc.Tree{}, model: "m", started: time.Now()}
	b.mu.Lock()
	b.runs[r.token] = r
	b.mu.Unlock()
	list := b.claudeRunList()
	if len(list.Runs) != 1 || list.Runs[0].Container != spec.Name || list.Runs[0].CtrPID != 57 || list.Runs[0].RSS != 3<<20 {
		t.Fatalf("%+v", list.Runs)
	}
}

// A run's environment names the run, so its pid is found; each run its
// own id, and the id never goes into the container.
func TestCtrEnvNamesTheRun(t *testing.T) {
	tg, _ := ctrBox(t)
	c := claudeCLI{path: tg.Claude, ctr: tg}
	one, two := c.ctrEnv([]string{"PATH=/bin"}), c.ctrEnv([]string{"PATH=/bin", claudectr.RunEnv + "=old"})
	_, id1, ok1 := ctrSpecOf(&exec.Cmd{Env: one})
	_, id2, ok2 := ctrSpecOf(&exec.Cmd{Env: two})
	if !ok1 || !ok2 || len(id1) != 16 || id1 == id2 || id2 == "old" {
		t.Fatalf("ids %q %q", id1, id2)
	}
}

// A SOCKS proxy for a run in a container on a Linux host is bridged on the
// containers' gateway address when it is this computer's, and refused when
// it isn't (rootless docker).
func TestCtrProxySOCKSBridgedOnTheGateway(t *testing.T) {
	tg, _ := ctrBox(t)
	wasLinux, wasLocal, wasGW := ctrLinux, ctrLocalAddr, tg.Gateway
	t.Cleanup(func() { ctrLinux, ctrLocalAddr, tg.Gateway = wasLinux, wasLocal, wasGW })
	ctrLinux, tg.Gateway = true, "127.0.0.1"
	ctrLocalAddr = func(string) bool { return true }
	binary := claudeCLI{path: tg.Claude, ctr: tg}
	env, err := binary.proxied(context.Background(), []string{"ALL_PROXY=socks5://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range env {
		found = found || strings.HasPrefix(e, "ALL_PROXY=http://u:") && strings.Contains(e, "@host.docker.internal:")
	}
	if !found {
		t.Fatalf("not bridged: %v", env)
	}
	ctrLocalAddr = func(string) bool { return false }
	if _, err := binary.proxied(context.Background(), []string{"ALL_PROXY=socks5://127.0.0.1:1"}); err == nil || !strings.Contains(err.Error(), "no way out") {
		t.Fatalf("a gateway that isn't this computer's: %v", err)
	}
}
