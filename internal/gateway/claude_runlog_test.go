package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/netproxy"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/testenv"
)

// A run's proxy is in app.log with no login or password, direct says
// direct, and anything that can't be read, or still looks like it holds a
// credential, is unknown (T-388).
func TestClaudeRunLogProxyIsRedactedOrUnknown(t *testing.T) {
	for _, c := range []struct {
		name, choice string
		env          []string
		want         string
	}{
		{name: "login dropped", choice: "http://alice:s3cr3t@proxy.example:3128", want: "http://proxy.example:3128"},
		{name: "direct", choice: "direct", want: "direct"},
		{name: "unreadable", choice: "http://user:pass", want: "unknown"},
		{name: "credential in the query", choice: "http://proxy.example:3128/?password=hunter2", want: "unknown"},
		{name: "credential in the path", choice: "http://proxy.example:3128/user:pass", want: "unknown"},
		{name: "a saved proxy that is gone", choice: "@not-a-saved-proxy", want: "unknown"},
		{name: "login dropped from the environment", env: []string{"HTTPS_PROXY=http://bob:hunter2@envproxy.example:8080"}, want: "http://envproxy.example:8080"},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := c.env
			if env == nil {
				env = []string{}
			}
			if got := claudeRunProxy(c.choice, env); got != c.want {
				t.Errorf("claudeRunProxy(%q, %v) = %q, want %q", c.choice, env, got, c.want)
			}
		})
	}
}

// The version a run logs is read where Claude Code is installed, running
// nothing; in a container it is the build its path names; one that can't be
// read is empty here (logged unknown) (T-388).
func TestClaudeRunLogVersion(t *testing.T) {
	dir := t.TempDir()
	npm := filepath.Join(dir, "node_modules", "@anthropic-ai", "claude-code", "cli.js")
	if err := os.MkdirAll(filepath.Dir(npm), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(npm, []byte("//\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(npm), "package.json"), []byte(`{"version":"2.1.316"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := claudeRunVersion(claudeCLI{path: npm}); got != "2.1.316" {
		t.Errorf("installed version = %q, want 2.1.316", got)
	}
	if got := claudeRunVersion(claudeCLI{path: "/opt/x/claude/2.1.300/claude", ctr: &ctrTarget{}}); got != "2.1.300" {
		t.Errorf("container version = %q, want 2.1.300", got)
	}
	if got := claudeRunVersion(claudeCLI{path: "/opt/x/claude/bin/claude", ctr: &ctrTarget{}}); got != "" {
		t.Errorf("container path with no version = %q, want empty", got)
	}
	plain := filepath.Join(dir, "claude")
	if err := os.WriteFile(plain, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := claudeRunVersion(claudeCLI{path: plain}); got != "" {
		t.Errorf("unreadable version = %q, want empty", got)
	}
}

// Each Claude Code run writes one line to app.log: the account it is for,
// where it runs (a container's name or this machine), the proxy it exits
// through (with no login) or direct, and the Claude Code it starts with its
// path and version (T-388). Two accounts each run a turn: one on this
// machine through a proxy with a login, one in its container directly.
func TestClaudeRunLogNamesAccountWhereProxyAndVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for Claude Code")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	if err := os.MkdirAll(filepath.Dir(provider.Path()), 0o755); err != nil {
		t.Fatal(err)
	}

	// the host account's Claude Code
	hbin := t.TempDir()
	script := `#!/bin/sh
while read -r line; do
  echo '{"type":"stream_event","event":{"type":"message_start","message":{"id":"m","model":"claude-sonnet-5","usage":{"input_tokens":1}}}}'
  echo '{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}}'
  echo '{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}}'
  echo '{"type":"stream_event","event":{"type":"message_stop"}}'
  echo '{"type":"result","subtype":"success","is_error":false,"result":""}'
done
`
	testenv.Program(t, filepath.Join(hbin, "claude"), script)
	t.Setenv("PATH", hbin+string(os.PathListSeparator)+os.Getenv("PATH"))
	runsEndWithTest(t, hbin)

	// the container account's
	tg, cdDir := ctrBox(t)
	wasFor, wasLinux := ctrFor, ctrLinux
	ctrLinux = false
	ctrFor = func(dir string) (*ctrTarget, error) {
		if dir == tg.ConfigDir {
			return tg, nil
		}
		return nil, nil
	}
	t.Cleanup(func() { ctrFor, ctrLinux = wasFor, wasLinux })

	logs := keepLog(t)
	s := New()
	t.Cleanup(s.subscription.abortAll)
	req := &Request{Messages: []Message{{Role: "user", Parts: []Part{{Kind: Text, Text: "hi"}}}}}

	ctx := netproxy.With(context.Background(), "http://alice:s3cr3t@proxy.example:3128")
	run, _, err := s.subscription.start(ctx, req, "claude-sonnet-5", "", "claude\x00host@x.io", nil)
	if err != nil {
		t.Fatalf("host turn: %v", err)
	}
	run.abort()

	run, _, err = s.subscription.start(netproxy.With(context.Background(), "direct"), req, "claude-sonnet-5", tg.ConfigDir, "claude\x00box@x.io", nil)
	if err != nil {
		t.Fatalf("container turn: %v", err)
	}
	run.abort()
	_ = cdDir

	got := logs.String()
	if strings.Contains(got, "alice") || strings.Contains(got, "s3cr3t") {
		t.Fatalf("the proxy's login is in the log:\n%s", got)
	}
	hostLine := logLineWith(t, got, "account=host@x.io")
	for _, want := range []string{
		"kind=turn", "where=host", "proxy=http://proxy.example:3128",
		"claude=" + provider.LogName(logSafe(filepath.Join(hbin, "claude"))),
	} {
		if !strings.Contains(hostLine, want) {
			t.Errorf("host line lacks %q: %s", want, hostLine)
		}
	}
	boxLine := logLineWith(t, got, "account=box@x.io")
	for _, want := range []string{
		"kind=turn", "where=container:" + tg.Name, "proxy=direct",
		"claude=" + provider.LogName(logSafe(tg.Claude)), "version=2.1.300",
	} {
		if !strings.Contains(boxLine, want) {
			t.Errorf("container line lacks %q: %s", want, boxLine)
		}
	}
}

// logLineWith is the one logged line holding want, failing the test when
// there is none or more than one.
func logLineWith(t *testing.T, logs, want string) string {
	t.Helper()
	var found []string
	for _, l := range strings.Split(logs, "\n") {
		if strings.Contains(l, want) {
			found = append(found, l)
		}
	}
	if len(found) != 1 {
		t.Fatalf("lines with %q: %d\n%s", want, len(found), logs)
	}
	return found[0]
}

// A conversation that moves to another Claude account says in app.log
// which account it was on and which it went to (T-388).
func TestClaudeRunLogAffinitySwitchSaysFromTo(t *testing.T) {
	home := t.TempDir()
	testenv.SetHome(t, home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	forgetClaudeAffinityForTest()
	t.Cleanup(forgetClaudeAffinityForTest)
	t.Cleanup(func() { _ = os.Remove(claudeAffinityPath()) })
	logs := keepLog(t)
	acct := func(user string) provider.Provider {
		return provider.Provider{ID: "claude", Account: &provider.Account{Agent: "claude", User: user}}
	}
	claudeAnswers("conv-1|claude-sonnet-5", "claude-sonnet-5", acct("a@example.com"))
	claudeAnswers("conv-1|claude-sonnet-5", "claude-sonnet-5", acct("a@example.com"))
	if strings.Contains(logs.String(), "account switched") {
		t.Fatalf("the same account logged a switch:\n%s", logs.String())
	}
	claudeAnswers("conv-1|claude-sonnet-5", "claude-sonnet-5", acct("b@example.com"))
	line := logLineWith(t, logs.String(), "conversation's account switched")
	for _, want := range []string{"from=a@example.com", "to=b@example.com"} {
		if !strings.Contains(line, want) {
			t.Errorf("switch line lacks %q: %s", want, line)
		}
	}
}

// A one-off run logs the same line with its kind: a model test (`test`) or
// a /usage read (`usage`), for the saved account whose config directory it
// is, on this machine and direct (T-388).
func TestClaudeRunLogOneOffs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for Claude Code")
	}
	home := t.TempDir()
	testenv.SetHome(t, home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	if err := os.MkdirAll(filepath.Dir(provider.Path()), 0o755); err != nil {
		t.Fatal(err)
	}
	const user = "warm@example.com"
	oauth := map[string]any{"claudeAiOauth": map[string]any{
		"accessToken": "tok-w", "refreshToken": "r-w",
		"expiresAt": time.Now().Add(time.Hour).UnixMilli(), "subscriptionType": "max",
	}}
	logins := []map[string]any{{
		"agent": "claude", "user": user, "plan": "max", "on": true, "seen": time.Now(),
		"auth": oauth, "profile": map[string]any{"emailAddress": user},
	}}
	if err := os.WriteFile(filepath.Join(filepath.Dir(provider.Path()), "logins.json"), mustJSON(logins), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(user))
	dir := filepath.Join(filepath.Dir(provider.Path()), "claude-accounts", hex.EncodeToString(sum[:])[:16])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(`{"hasCompletedOnboarding": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	provider.ForgetAccounts()
	t.Cleanup(provider.ForgetAccounts)
	fakeWarmClaude(t, `{"type":"result","is_error":false,"result":"Current session: 13% used"}`, 0)
	logs := keepLog(t)
	ctx := netproxy.With(context.Background(), "direct")
	if err := askClaude(ctx, dir, "haiku"); err != nil {
		t.Fatalf("model test: %v", err)
	}
	if _, err := claudeUsage(ctx, dir); err != nil {
		t.Fatalf("/usage: %v", err)
	}
	for _, kind := range []string{"kind=test", "kind=usage"} {
		line := logLineWith(t, logs.String(), kind)
		for _, want := range []string{"account=" + user, "where=host", "proxy=direct", "version=unknown"} {
			if !strings.Contains(line, want) {
				t.Errorf("%s line lacks %q: %s", kind, want, line)
			}
		}
	}
}
