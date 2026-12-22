package gateway

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/brand"
	"github.com/yetone/magpie/internal/claudectr"
	"github.com/yetone/magpie/internal/egress"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/testenv"
)

// fakeCtrShim stands in for the shim (claude-ctr-exec) and the Claude Code
// it runs in the container: it writes its arguments, environment and
// folder to dir, then answers as Claude Code's -p does.
const fakeCtrShim = `#!/bin/sh
dir=@DIR@
printf '%s\n' "$@" > "$dir/args"
env > "$dir/env"
pwd -P > "$dir/pwd"
case " $* " in
*" stream-json "*)
  while read -r line; do
    echo '{"type":"stream_event","event":{"type":"message_start","message":{"id":"m","model":"claude-sonnet-5","usage":{"input_tokens":1}}}}'
    echo '{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"in the box"}}}'
    echo '{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}}'
    echo '{"type":"stream_event","event":{"type":"message_stop"}}'
    echo '{"type":"result","subtype":"success","is_error":false,"result":""}'
  done ;;
*)
  cat > /dev/null
  echo '{"type":"result","subtype":"success","is_error":false,"result":"boxed"}' ;;
esac
`

// ctrBox is a saved account's container for a test: ctrFor gives it for
// every run, and the shim is fakeCtrShim, which writes to dir.
func ctrBox(t *testing.T) (*ctrTarget, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for the shim")
	}
	for _, p := range []string{filepath.Join(claudectr.ToolsDir(), "claude", "2.1.300", "claude"), filepath.Join(claudectr.ToolsDir(), "bin", "1.2.3", brand.Name())} {
		testenv.Program(t, p, "#!/bin/sh\n")
	}
	configDir := filepath.Join(t.TempDir(), claudectr.AccountKey("a@x.io"))
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	work, err := claudeWorkDir()
	if err != nil {
		t.Fatal(err)
	}
	on := true
	tg, err := claudectr.NewTarget(claudectr.Config{Enabled: true, Accounts: map[string]claudectr.Spec{"a@x.io": {Enabled: &on}}}, configDir, work, "1.2.3")
	if err != nil || tg == nil {
		t.Fatalf("%v %v", tg, err)
	}
	if err := os.MkdirAll(tg.RunRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	tg.Callback = "http://host.docker.internal:4242"
	dir := t.TempDir()
	shim := filepath.Join(dir, "shim")
	testenv.Program(t, shim, strings.ReplaceAll(fakeCtrShim, "@DIR@", dir))
	wasFor, wasShim := ctrFor, ctrShim
	ctrFor = func(string) (*ctrTarget, error) { return tg, nil }
	ctrShim = shim
	// what is written in the account's folder is asked of the container
	// (T-386), noted here: no docker is run
	ctrAsked(t)
	// the box's network has no fence of its own (Ensure isn't run): its
	// proxy is let through, as a fenced network's is
	wasOpen := claudectr.OpenFence
	claudectr.OpenFence = func(claudectr.NetNS, string, string) error { return nil }
	t.Cleanup(func() { ctrFor, ctrShim, claudectr.OpenFence = wasFor, wasShim, wasOpen })
	runsEndWithTest(t, dir)
	return tg, dir
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A turn on an account in a container runs through the shim: Claude Code
// and the MCP helper are the container's, the run's folder the account's
// own run folder, its callback the containers' listener, its session kept
// under the project of the container's work folder, and a caller's own
// folder named in its prompt is not where it runs (the container has no
// such folder).
func TestCtrTurnRunsInTheAccountsContainer(t *testing.T) {
	tg, dir := ctrBox(t)
	s := New()
	t.Cleanup(s.subscription.abortAll)
	p := provider.Provider{ID: "claude", Account: &provider.Account{Agent: "claude", User: "u"}}
	caller := t.TempDir()
	body := `{"model":"claude-sonnet-5","max_tokens":100,"system":"Primary working directory: ` + caller + `","tools":[{"name":"read","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"hi"}]}`
	rec := httptest.NewRecorder()
	var u Usage
	if code, msg := s.serveClaudeSubscription(rec, httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body)), provider.Anthropic, p, "claude-sonnet-5", []byte(body), &u); code != 200 {
		t.Fatalf("%d %s", code, msg)
	}
	if !strings.Contains(rec.Body.String(), "in the box") {
		t.Fatalf("answer: %s", rec.Body)
	}
	args := strings.Split(readFile(t, filepath.Join(dir, "args")), "\n")
	if len(args) < 3 || args[0] != claudectr.ExecCommand || args[1] != "--" || args[2] != tg.Claude {
		t.Fatalf("not the shim running the container's Claude Code: %q", args[:min(3, len(args))])
	}
	i := slices.Index(args, "--mcp-config")
	if i < 0 || !strings.Contains(args[i+1], `"command":"`+tg.Helper+`"`) {
		t.Fatalf("the MCP helper isn't the container's magpie: %v", args)
	}
	if env := readFile(t, filepath.Join(dir, "env")); !strings.Contains(env, claudectr.ShimEnv+"=") || !strings.Contains(env, `"name":"`+tg.Name+`"`) {
		t.Fatalf("the shim isn't told its container:\n%s", env)
	}
	work, _ := claudeWorkDir()
	if got, want := strings.TrimSpace(readFile(t, filepath.Join(dir, "pwd"))), evalSymlinks(work); got != want {
		t.Fatalf("the run went to %s, not magpie's folder %s (the caller's %s)", got, want, caller)
	}
	callbacks, _ := filepath.Glob(filepath.Join(tg.RunRoot, "*", "callback"))
	if len(callbacks) != 1 {
		t.Fatalf("the run's folder isn't in the account's run folder: %v", callbacks)
	}
	if cb := readFile(t, callbacks[0]); !strings.HasPrefix(cb, tg.Callback+claudeMCPPath) {
		t.Fatalf("callback %q", cb)
	}
	want := filepath.Join(claudeConfigDir(), "projects", claudeProjectName("/home/dev/work"))
	found := false
	s.subscription.mu.Lock()
	for _, run := range s.subscription.runs {
		found = found || slices.Contains(run.sessions, want)
	}
	for _, run := range s.subscription.idle {
		found = found || slices.Contains(run.sessions, want)
	}
	s.subscription.mu.Unlock()
	if !found {
		t.Fatalf("no run keeps its session under %s", want)
	}
}

// A test, a warm-up and a /usage read of an account in a container run
// there too, in the account's run folder.
func TestCtrOneOffsRunInTheContainer(t *testing.T) {
	tg, dir := ctrBox(t)
	if err := askClaude(context.Background(), tg.ConfigDir, "haiku"); err != nil {
		t.Fatal(err)
	}
	args := readFile(t, filepath.Join(dir, "args"))
	if !strings.HasPrefix(args, claudectr.ExecCommand+"\n--\n"+tg.Claude+"\n") {
		t.Fatalf("the test didn't run in the container: %q", args)
	}
	pwd := strings.TrimSpace(readFile(t, filepath.Join(dir, "pwd")))
	if root := evalSymlinks(tg.RunRoot); !strings.HasPrefix(pwd, root+string(filepath.Separator)) {
		t.Fatalf("the test worked in %s, not under %s", pwd, root)
	}
	_ = os.Remove(filepath.Join(dir, "args"))
	got, err := claudeUsage(context.Background(), tg.ConfigDir)
	if err != nil || !strings.HasPrefix(got, "boxed") {
		t.Fatalf("%q %v", got, err)
	}
	if args := readFile(t, filepath.Join(dir, "args")); !strings.HasPrefix(args, claudectr.ExecCommand+"\n") {
		t.Fatalf("/usage didn't run in the container: %q", args)
	}
}

// A container that can't be made or doesn't answer is the run's error:
// nothing runs on this machine's Claude Code instead.
func TestCtrFailureNeverFallsBackToThisMachine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for Claude Code")
	}
	dir := t.TempDir()
	testenv.Program(t, filepath.Join(dir, "claude"), "#!/bin/sh\ntouch "+dir+"/ran\necho '{\"type\":\"result\",\"is_error\":false,\"result\":\"here\"}'\n")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	was := ctrFor
	ctrFor = func(string) (*ctrTarget, error) { return nil, errors.New("the container is down") }
	t.Cleanup(func() { ctrFor = was })
	if err := askClaude(context.Background(), "/acct", "haiku"); err == nil || !strings.Contains(err.Error(), "container is down") {
		t.Fatalf("test: %v", err)
	}
	if _, err := claudeUsage(context.Background(), "/acct"); err == nil || !strings.Contains(err.Error(), "container is down") {
		t.Fatalf("usage: %v", err)
	}
	s := New()
	t.Cleanup(s.subscription.abortAll)
	p := provider.Provider{ID: "claude", Account: &provider.Account{Agent: "claude", User: "u"}}
	body := `{"model":"claude-sonnet-5","max_tokens":100,"messages":[{"role":"user","content":"hi"}]}`
	var u Usage
	if code, msg := s.serveClaudeSubscription(httptest.NewRecorder(), httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body)), provider.Anthropic, p, "claude-sonnet-5", []byte(body), &u); code == 200 || !strings.Contains(msg, "container is down") {
		t.Fatalf("turn: %d %s", code, msg)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil {
		t.Fatal("this machine's Claude Code ran")
	}
}

// Claude Code in a container keys a trusted folder, and names a session's
// project, by the container's work folder; a one-off's session is removed
// from there.
func TestCtrTrustAndSessionsByTheContainersFolder(t *testing.T) {
	tg, _ := ctrBox(t)
	binary := claudeCLI{path: tg.Claude, ctr: tg}
	if got := claudeTrustKeys(binary, tg.HostWork); !slices.Equal(got, []string{"/home/dev/work"}) {
		t.Fatalf("trust keys %v", got)
	}
	project := filepath.Join(tg.ConfigDir, "projects", claudeProjectName("/home/dev/work"))
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	sid := "5f0c3a52-0000-4000-8000-000000000001"
	session := filepath.Join(project, sid+".jsonl")
	if err := os.WriteFile(session, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	asked := ctrAsked(t)
	dropOneOff(binary, tg.ConfigDir, tg.HostWork, sid)
	// removed by the container, never by this machine in the account's
	// folder (T-386)
	if got := asked.list(); !slices.Equal(got, []string{"drop " + sid + " " + project}) {
		t.Fatalf("the container was asked %q", got)
	}
	if _, err := os.Stat(session); err != nil {
		t.Fatal("this machine removed the one-off's session in the container's folder")
	}
	if got := binary.file(filepath.Join(tg.RunRoot, "r", "append.md")); got != "/var/tmp/run/r/append.md" {
		t.Fatalf("file %s", got)
	}
}

// The interactive mode's helper is the container's magpie, running the
// container's Claude Code; as root only with uid 0.
func TestCtrTUICommand(t *testing.T) {
	tg, _ := ctrBox(t)
	binary := claudeCLI{path: tg.Claude, ctr: tg}
	cmd, err := binary.tuiCommand(context.Background(), "-p")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{claudectr.ExecCommand, "--", tg.Helper, "claude-tui-helper", tg.Claude, "-p"}; !slices.Equal(cmd.Args[1:], want) {
		t.Fatalf("%q", cmd.Args)
	}
	if binary.root() {
		t.Fatal("uid 1000 is root")
	}
	if exe, _ := binary.exe(); exe != tg.Helper {
		t.Fatalf("exe %s", exe)
	}
}

// A run in a container has magpie's proxy alone, reached as
// host.docker.internal with its key, which never goes through a proxy; a
// tunnel through it goes on through the user's proxy on this computer's
// loopback (T-308: the container's network has no way out of its own).
func TestCtrProxyAddressRewritten(t *testing.T) {
	tg, _ := ctrBox(t)
	binary := claudeCLI{path: tg.Claude, ctr: tg}
	asked := make(chan string, 1)
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	go func() {
		c, err := up.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		req, err := http.ReadRequest(bufio.NewReader(c))
		if err == nil {
			asked <- req.Method + " " + req.Host
		}
		io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
	}()
	env, err := binary.proxied(context.Background(), []string{"HTTPS_PROXY=http://" + up.Addr().String(), "http_proxy=http://localhost:7891", "PATH=/bin"})
	if err != nil {
		t.Fatal(err)
	}
	var mine *url.URL
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		switch {
		case k == "HTTPS_PROXY":
			mine, _ = url.Parse(v)
		case strings.EqualFold(k, "http_proxy") && strings.Contains(v, "7891"):
			t.Errorf("the user's proxy is given to the container: %v", env)
		}
	}
	if mine == nil || mine.Hostname() != "host.docker.internal" || mine.User == nil {
		t.Fatalf("not magpie's proxy: %v", env)
	}
	if !slices.ContainsFunc(env, func(e string) bool {
		k, v, _ := strings.Cut(e, "=")
		return strings.EqualFold(k, "NO_PROXY") && strings.Contains(v, "host.docker.internal")
	}) {
		t.Errorf("host.docker.internal goes through the proxy: %v", env)
	}
	c, err := net.Dial("tcp", "127.0.0.1:"+mine.Port())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	key, _ := mine.User.Password()
	fmt.Fprintf(c, "CONNECT api.anthropic.com:443 HTTP/1.1\r\nHost: api.anthropic.com:443\r\nProxy-Authorization: Basic %s\r\n\r\n", base64.StdEncoding.EncodeToString([]byte("u:"+key)))
	select {
	case got := <-asked:
		if got != "CONNECT api.anthropic.com:443" {
			t.Fatalf("the user's proxy was asked %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the tunnel didn't go through the user's proxy")
	}
	if got := ctrHostAddr("http://user:pw@10.0.0.2:3128"); got != "http://user:pw@10.0.0.2:3128" {
		t.Errorf("a proxy elsewhere became %s", got)
	}
}

// A run's MCP helper calls back on the containers' listener, which serves
// that path alone and only a run's token; this machine's runs call the
// gateway.
func TestCtrCallbackListener(t *testing.T) {
	if got := (claudeCLI{path: "claude"}).callbackBase(); got != callbackBaseURL() {
		t.Fatalf("this machine's run calls back on %s", got)
	}
	if _, err := ctrCallback("0.0.0.0:0", ""); err == nil {
		t.Fatal("a listener on every address")
	}
	t.Cleanup(func() {
		ctrListeners.Lock()
		for k, srv := range ctrListeners.srv {
			_ = srv.Close()
			delete(ctrListeners.srv, k)
			delete(ctrListeners.m, k)
		}
		ctrListeners.Unlock()
	})
	if runtime.GOOS == "linux" {
		if _, err := ctrCallback("auto", "172.31.255.1"); err == nil || !strings.Contains(err.Error(), "no address of this computer's") {
			t.Fatalf("a gateway that isn't this computer's: %v", err)
		}
	}
	explicit, err := ctrCallback("127.0.0.2:0", "")
	if err == nil && !strings.HasPrefix(explicit, "http://127.0.0.2:") {
		t.Fatalf("a callback the file names is reached at %s", explicit)
	}
	base, err := ctrCallback("auto", "")
	if runtime.GOOS == "linux" {
		was := ctrLocalAddr
		ctrLocalAddr = func(string) bool { return true }
		base, err = ctrCallback("auto", "127.0.0.1")
		ctrLocalAddr = was
	}
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := ctrCallback("127.0.0.1:0", ""); again == base {
		t.Fatalf("an address the file names shares auto's listener: %s", again)
	}
	if again, _ := ctrCallback("auto", "127.0.0.1"); runtime.GOOS != "linux" && again != base {
		t.Fatalf("a second listener: %s, %s", base, again)
	}
	if !regexp.MustCompile(`^http://host\.docker\.internal:\d+$`).MatchString(base) {
		t.Fatalf("base %s", base)
	}
	port := strings.TrimPrefix(base, "http://host.docker.internal:")
	local := "http://127.0.0.1:" + port
	b := newSubscriptionBridge()
	token := randomToken()
	b.mu.Lock()
	b.runs[token] = &subscriptionRun{bridge: b, token: token, pending: map[string]chan mcpToolResult{}}
	b.mu.Unlock()
	t.Cleanup(func() { b.mu.Lock(); delete(b.runs, token); b.mu.Unlock() })
	post := func(path string) int {
		t.Helper()
		res, err := http.Post(local+path, "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := post(claudeMCPPath + token); code != http.StatusBadRequest {
		t.Fatalf("a run's call: %d, want the bridge's 400 for an empty call", code)
	}
	if code := post(claudeMCPPath + "nope"); code != http.StatusNotFound {
		t.Fatalf("an unknown token: %d", code)
	}
	if code := post("/v1/messages"); code != http.StatusNotFound {
		t.Fatalf("the gateway's route: %d", code)
	}
}

// Every hook in the bridge's files is there, each marked, so a merge from
// upstream that drops one fails here rather than running an account's
// Claude Code on this machine.
func TestCtrHooksPresent(t *testing.T) {
	const mark = "// flyingfish: claudectr"
	want := map[string][]string{
		"claude_subscription.go": {
			"ctr  *ctrTarget " + mark, "binary, err := claudeBinaryIn(configDir) " + mark,
			"os.MkdirTemp(binary.tempRoot(), claudeTempPrefix()) " + mark, "binary.callbackBase()+claudeMCPPath+token",
			"claudeSessions(configDir, binary.inCtr(work)) " + mark, "replaySession(sessions, binary.inCtr(work), model, req)",
			// T-386: a session in a saved account's folder removed inside it
			"if removeSessionIn(dir, sid) { " + mark,
			"b, err := sessionRead(filepath.Join(dir, sid+\".jsonl\")) " + mark,
			"if err := sessionWrite(filepath.Join(dir, id+\".jsonl\"), lines); err != nil { " + mark,
			"sessionStat(filepath.Join(dir, s.session+\".jsonl\")); err == nil { " + mark,
		},
		"claude_replay.go": {"if err := sessionWrite(filepath.Join(dir, t.sid+\".jsonl\"), t.b); err != nil { " + mark},
		"claude_warmup.go": {
			"claudeBinaryIn(configDir) " + mark, "os.MkdirTemp(binary.tempRoot(), claudeTempPrefix()) " + mark,
			"if binary.wsl != nil || binary.ctr != nil { " + mark, "claudeSessions(configDir, binary.inCtr(work)), sid) " + mark,
			// T-386: the account's folder marked, and a session removed, by
			// its container
			"ctrMarkFor(binary) " + mark, "if ctrMarkFor(binary, claudeTrustKeys(binary, work)...) { " + mark,
			"if ctrDropFor(binary, claudeSessions(configDir, binary.inCtr(work)), sid) { " + mark,
		},
		"claude_compact.go": {"claudeBinaryIn(configDir) " + mark, "claudeSessions(configDir, binary.inCtr(work)) " + mark,
			"b, err := sessionRead(filepath.Join(d, sid+\".jsonl\")) " + mark, "if err := sessionWrite(filepath.Join(dir, id+\".jsonl\"), lines); err != nil { " + mark},
		"../cli/main.go":     {"claudectr.Main(os.Args[1:]); ok { " + mark, `case "claude-ctr": ` + mark},
		"../cli/help_cli.go": {`case "claude-ctr": ` + mark},
		// Phase 2: the containers' rooms, memory, pids and reconciling
		"claude_room.go":               {"most, why := c.runsMost() " + mark, "letGoForRoom(most, c) { " + mark, "if !room.holds(run) { " + mark},
		"claude_rss.go":                {"rss, ok := ctrRunRSS(r, t) " + mark, "budget, why := ctrRunBudget(r) " + mark},
		"claude_runs.go":               {"c.Container, c.CtrPID = ctrRunOf(r) " + mark, "ctrRunRSS(r, tree); ok { " + mark},
		"gateway.go":                   {`bg.Go("keepCtrsReconciled", func() { keepCtrsReconciled(ctx) }) ` + mark},
		"../provider/claude_signin.go": {"if c, ok := ctrSignInCLI(user, env); ok { " + mark},
		"../cli/claude_code_cli.go":    {"tail = append(tail, ctrRunSaid(r)...) " + mark},
		"../provider/install.go":       {"if ok && c.ctr != nil { " + mark},
		// T-373: the loop stops a lapsed, banned or disabled account's container
		"claude_ctr_room.go": {"claudectr.Reconcile(ctx, Version, ctrBusy, provider.ClaudeCtrAccountDead)"},
	}
	count := map[string]int{"claude_subscription.go": 23, "claude_warmup.go": 11, "claude_compact.go": 4, "claude_replay.go": 1, "../cli/main.go": 5, "../cli/help_cli.go": 2,
		"claude_room.go": 10, "claude_rss.go": 2, "claude_runs.go": 6, "gateway.go": 1, "../provider/claude_signin.go": 6, "../cli/claude_code_cli.go": 1, "../provider/install.go": 1}
	for file, lines := range want {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		for _, l := range lines {
			if !strings.Contains(src, l) {
				t.Errorf("%s: no %q", file, l)
			}
		}
		n := 0
		sc := bufio.NewScanner(strings.NewReader(src))
		for sc.Scan() {
			if strings.Contains(sc.Text(), mark) {
				n++
			}
		}
		if n != count[file] {
			t.Errorf("%s: %d lines marked, want %d", file, n, count[file])
		}
	}
	src := readFile(t, "claude_subscription.go")
	for _, fn := range []string{"command", "root", "proxied", "file", "exe", "tuiCommand"} {
		re := regexp.MustCompile(`func \(c claudeCLI\) ` + fn + `\([^\n]*\n\tif c\.ctr != nil \{ ` + regexp.QuoteMeta(mark))
		if !re.MatchString(src) {
			t.Errorf("claudeCLI.%s doesn't start with its container's branch", fn)
		}
	}
	// and a sign-in's Claude Code, in a container when the file says so
	signin := readFile(t, "../provider/claude_signin.go")
	for _, fn := range []string{"command", "probe", "env", "proxied"} {
		re := regexp.MustCompile(`func \(c claudeCLI\) ` + fn + `\([^\n]*\n\tif c\.ctr != nil \{ ` + regexp.QuoteMeta(mark))
		if !re.MatchString(signin) {
			t.Errorf("the sign-in's claudeCLI.%s doesn't start with its container's branch", fn)
		}
	}
}

// ctrAsks are what the containers were asked to write in their accounts'
// folders (ctrMark, ctrDrop), as "mark <keys…>" and "drop <sid> <dirs…>".
type ctrAsks struct {
	sync.Mutex
	asked []string
}

func (a *ctrAsks) list() []string {
	a.Lock()
	defer a.Unlock()
	return slices.Clone(a.asked)
}

// ctrAsked has ctrMark and ctrDrop noted, not run, for the test.
func ctrAsked(t *testing.T) *ctrAsks {
	t.Helper()
	a := &ctrAsks{}
	wasMark, wasDrop := ctrMark, ctrDrop
	ctrMark = func(_ *ctrTarget, keys []string) error {
		a.Lock()
		defer a.Unlock()
		a.asked = append(a.asked, strings.TrimSpace("mark "+strings.Join(keys, " ")))
		return nil
	}
	ctrDrop = func(_ *ctrTarget, sid string, dirs []string) error {
		a.Lock()
		defer a.Unlock()
		a.asked = append(a.asked, "drop "+sid+" "+strings.Join(dirs, " "))
		return nil
	}
	t.Cleanup(func() { ctrMark, ctrDrop = wasMark, wasDrop })
	return a
}

// A run in a container has its account's onboarding and the folder it
// works in marked by the container (T-386), never by this machine in the
// account's folder: magpie's work folder, a caller's, and with a folder of
// the run's own, onboarding alone.
func TestCtrMarksAskedOfTheContainer(t *testing.T) {
	tg, _ := ctrBox(t)
	asked := ctrAsked(t)
	binary := claudeCLI{path: tg.Claude, ctr: tg}
	trustWork(binary, tg.ConfigDir, tg.HostWork)
	trustCaller(binary, tg.ConfigDir, tg.HostWork)
	trustWork(binary, tg.ConfigDir, filepath.Join(t.TempDir(), "own"))
	want := []string{"mark /home/dev/work", "mark /home/dev/work", "mark"}
	if got := asked.list(); !slices.Equal(got, want) {
		t.Fatalf("asked %q, want %q", got, want)
	}
	if _, err := os.Lstat(filepath.Join(tg.ConfigDir, ".claude.json")); !os.IsNotExist(err) {
		t.Fatalf("this machine wrote the account's .claude.json (%v)", err)
	}
	// an account that runs here is not asked of any container
	trustWork(claudeCLI{path: "claude"}, tg.ConfigDir, tg.HostWork)
	if got := asked.list(); len(got) != len(want) {
		t.Fatalf("asked %q", got)
	}
}

// A session in a saved account's folder is removed inside that folder: a
// projects folder its container put a link in place of never has this
// machine remove a file the link leads to (T-386).
func TestRemoveSessionStaysInTheAccountsFolder(t *testing.T) {
	dir := savedClaudeDir(t)
	sid := "5f0c3a52-0000-4000-8000-000000000002"
	outside := filepath.Join(t.TempDir(), "-w")
	if err := os.MkdirAll(filepath.Join(outside, sid), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, sid+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(dir, "projects")); err != nil {
		t.Skipf("no links here: %v", err)
	}
	removeSession([]string{filepath.Join(dir, "projects", "-w")}, sid)
	for _, p := range []string{filepath.Join(outside, sid+".jsonl"), filepath.Join(outside, sid)} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s, outside the account's folder, was removed", p)
		}
	}

	// the account's own projects folder: removed as before
	if err := os.Remove(filepath.Join(dir, "projects")); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(dir, "projects", "-w")
	if err := os.MkdirAll(filepath.Join(own, sid), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(own, sid+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	removeSession([]string{own}, sid)
	for _, p := range []string{filepath.Join(own, sid+".jsonl"), filepath.Join(own, sid)} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("%s left", p)
		}
	}
}

// A session in a saved account's folder that is a link is not copied: its
// container would read what the link names in the copy (T-386).
func TestCopySessionNeverThroughALink(t *testing.T) {
	dir := savedClaudeDir(t)
	proj := filepath.Join(dir, "projects", "-w")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(host, []byte(`{"sessionId":"x","secret":"host"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sid := "5f0c3a52-0000-4000-8000-000000000003"
	if err := os.Symlink(host, filepath.Join(proj, sid+".jsonl")); err != nil {
		t.Skipf("no links here: %v", err)
	}
	if id, err := copySession([]string{proj}, sid, proj); err == nil {
		t.Fatalf("copied through a link to %s", id)
	}
	if _, err := cutSessionWhere([]string{proj}, sid, "x", func([]byte, bool) int { return 1 }); err == nil {
		t.Fatal("cut through a link")
	}
	ents, _ := os.ReadDir(proj)
	if len(ents) != 1 {
		t.Fatalf("a copy was made: %v", ents)
	}
	// its own session is copied
	own := "5f0c3a52-0000-4000-8000-000000000004"
	if err := os.WriteFile(filepath.Join(proj, own+".jsonl"), []byte(`{"sessionId":"`+own+`"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := copySession([]string{proj}, own, proj)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(proj, id+".jsonl")); err != nil || !strings.Contains(string(b), id) {
		t.Fatalf("copy: %s %v", b, err)
	}
}

// A lapse's `claude auth status` of an account in a container is asked of
// the container's Claude Code, through the shim, in the account's run
// folder, as its runs are (T-371).
func TestCtrAuthStatusAtLapseRunsInTheContainer(t *testing.T) {
	tg, dir := ctrBox(t)
	out, err := ctrAuthStatus(context.Background(), tg.ConfigDir, 5*time.Second)
	if err != nil || !strings.Contains(string(out), "boxed") {
		t.Fatalf("%q %v", out, err)
	}
	if args := readFile(t, filepath.Join(dir, "args")); args != claudectr.ExecCommand+"\n--\n"+tg.Claude+"\nauth\nstatus\n--json\n" {
		t.Fatalf("auth status didn't run in the container: %q", args)
	}
	env := readFile(t, filepath.Join(dir, "env"))
	if !strings.Contains(env, claudectr.ShimEnv+"=") || !strings.Contains(env, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1") {
		t.Fatalf("the shim isn't told its container, or traffic isn't off:\n%s", env)
	}
	// its only way out is magpie's proxy, as a run's (ctrProxied)
	if !strings.Contains(env, "HTTPS_PROXY=http://") || !strings.Contains(env, "@host.docker.internal:") {
		t.Fatalf("auth status isn't given magpie's proxy:\n%s", env)
	}
	pwd := strings.TrimSpace(readFile(t, filepath.Join(dir, "pwd")))
	if root := evalSymlinks(tg.RunRoot); !strings.HasPrefix(pwd, root+string(filepath.Separator)) {
		t.Fatalf("auth status worked in %s, not under %s", pwd, root)
	}
	if !provider.ClaudeAuthStatusInCtrSet() {
		t.Fatal("provider isn't told how a lapse's auth status runs in a container")
	}
}

// The user's region hold keeps a lapse's auth status in a container from
// going out, as it does a run's: no Claude Code starts.
func TestCtrAuthStatusAtLapseHeldByRegion(t *testing.T) {
	tg, dir := ctrBox(t)
	regionLookedUp(t, "CN")
	if err := settings.Save(settings.Settings{ClaudeRegionHold: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = settings.Save(settings.Settings{}) })
	if _, err := ctrAuthStatus(context.Background(), tg.ConfigDir, 5*time.Second); err == nil || !strings.Contains(err.Error(), egress.HeldWords) {
		t.Fatalf("held: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "args")); err == nil {
		t.Fatal("Claude Code started for a held auth status")
	}
}

// docker's own failure (exit 125-127, no JSON) is no answer of Claude
// Code's: an error, not an exit code the log reads as Claude Code's.
func TestCtrAuthStatusAtLapseDockerFailure(t *testing.T) {
	tg, dir := ctrBox(t)
	testenv.Program(t, ctrShim, "#!/bin/sh\nprintf '%s\\n' \"$@\" > "+dir+"/args\necho 'Error response from daemon: No such container'\nexit 125\n")
	if _, err := ctrAuthStatus(context.Background(), tg.ConfigDir, 5*time.Second); err == nil || !strings.Contains(err.Error(), "its container's run failed (exit 125)") {
		t.Fatalf("docker failure: %v", err)
	}
	testenv.Program(t, ctrShim, "#!/bin/sh\necho '{\"loggedIn\": false}'\nexit 1\n")
	out, err := ctrAuthStatus(context.Background(), tg.ConfigDir, 5*time.Second)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(out), "loggedIn") {
		t.Fatalf("Claude Code's own exit: %q %v", out, err)
	}
}

// A container that can't be made, or an account with none, is the ask's
// error: this machine's Claude Code is never asked instead.
func TestCtrAuthStatusAtLapseNeverOnThisMachine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for Claude Code")
	}
	dir := t.TempDir()
	testenv.Program(t, filepath.Join(dir, "claude"), "#!/bin/sh\ntouch "+dir+"/ran\necho '{\"loggedIn\": true}'\n")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	was := ctrFor
	t.Cleanup(func() { ctrFor = was })
	ctrFor = func(string) (*ctrTarget, error) { return nil, errors.New("the container is down") }
	if _, err := ctrAuthStatus(context.Background(), "/acct", 5*time.Second); err == nil || err.Error() != "its container isn't up: the container is down" {
		t.Fatalf("down: %v", err)
	}
	ctrFor = func(string) (*ctrTarget, error) { return nil, nil }
	if _, err := ctrAuthStatus(context.Background(), "/acct", 5*time.Second); err == nil || err.Error() != "it has no container here" {
		t.Fatalf("none: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil {
		t.Fatal("this machine's Claude Code ran")
	}
}
