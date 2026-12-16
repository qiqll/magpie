package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/claudectr"
)

// captureProviderLog has log write into a buffer for the test (T-388).
func captureProviderLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(old) })
	return &buf
}

// A Claude sign-in says in app.log where the account lands: in its own
// container here, named, or on this machine (T-388).
func TestClaudeSignInLogsWhereItLands(t *testing.T) {
	for _, c := range []struct {
		name   string
		hostOK bool
		want   string
	}{
		{"this machine", false, "where=host"},
		{"its container", true, "where=container:" + claudectr.Prefix() + claudectr.AccountKey("new@example.com")},
	} {
		t.Run(c.name, func(t *testing.T) {
			claudeHome(t)
			t.Setenv("CLAUDE_CONFIG_DIR", "")
			was := claudectr.HostOK
			claudectr.HostOK = c.hostOK
			t.Cleanup(func() { claudectr.HostOK = was })
			if c.hostOK {
				writeFile(t, claudectr.Path(), map[string]any{"enabled": true})
			}
			logs := captureProviderLog(t)
			auth, _ := json.Marshal(map[string]any{"claudeAiOauth": map[string]any{
				"accessToken": "tok-new", "refreshToken": "r-new",
				"expiresAt": time.Now().Add(time.Hour).UnixMilli(), "subscriptionType": "max",
			}})
			_, saved, err := addLoginOf(savedLogin{Agent: "claude", User: "new@example.com", Auth: auth}, true)
			if err != nil {
				t.Fatal(err)
			}
			line := providerLogLine(t, logs.String(), "claude: sign-in")
			for _, want := range []string{"account=" + saved, c.want} {
				if !strings.Contains(line, want) {
					t.Errorf("sign-in line lacks %q: %s", want, line)
				}
			}
		})
	}
}

// A switch says in app.log which Claude account it moved from and to
// (T-388).
func TestClaudeSwitchLogsFromTo(t *testing.T) {
	home := claudeHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	noAnthropic(t)
	claudeSignIn(t, home, time.Now().Add(time.Hour))
	writeFile(t, filepath.Join(home, ".claude.json"), map[string]any{"oauthAccount": map[string]any{"emailAddress": "own@example.com"}})
	far := time.Now().Add(24 * time.Hour).UnixMilli()
	writeFile(t, loginsPath(), []map[string]any{
		{"agent": "claude", "user": "other@example.com", "plan": "max", "seen": time.Now().Add(-time.Hour).UTC(),
			"profile": map[string]any{"emailAddress": "other@example.com"},
			"auth":    map[string]any{"claudeAiOauth": map[string]any{"accessToken": "tok-other", "refreshToken": "r-other", "expiresAt": far}}},
	})
	ForgetAccounts()
	t.Cleanup(ForgetAccounts)
	logs := captureProviderLog(t)
	if err := SwitchLogin("claude", "other@example.com"); err != nil {
		t.Fatal(err)
	}
	line := providerLogLine(t, logs.String(), "claude: switch account")
	for _, want := range []string{"from=own@example.com", "to=other@example.com"} {
		if !strings.Contains(line, want) {
			t.Errorf("switch line lacks %q: %s", want, line)
		}
	}
}

// The saved account a config directory belongs to is named, and the
// account a provider callback's context names is read back (T-388).
func TestClaudeRunLogAccountInDirAndCtx(t *testing.T) {
	claudeHome(t)
	far := time.Now().Add(24 * time.Hour).UnixMilli()
	writeFile(t, loginsPath(), []map[string]any{
		{"agent": "claude", "user": "a@example.com", "plan": "max", "seen": time.Now().UTC(),
			"profile": map[string]any{"emailAddress": "a@example.com"},
			"auth":    map[string]any{"claudeAiOauth": map[string]any{"accessToken": "tok-a", "refreshToken": "r-a", "expiresAt": far}}},
	})
	if got := ClaudeAccountInDir(claudeAccountDir("a@example.com")); got != "a@example.com" {
		t.Errorf("ClaudeAccountInDir = %q, want a@example.com", got)
	}
	if got := ClaudeAccountInDir(""); got != "" {
		t.Errorf("ClaudeAccountInDir(\"\") = %q", got)
	}
	if got := ClaudeAccountInDir(filepath.Join(t.TempDir(), "nowhere")); got != "" {
		t.Errorf("ClaudeAccountInDir(unknown) = %q", got)
	}
	ctx := withClaudeAccount(context.Background(), "c@example.com")
	if got := ClaudeAccountInCtx(ctx); got != "c@example.com" {
		t.Errorf("ClaudeAccountInCtx = %q", got)
	}
	if got := ClaudeAccountInCtx(context.Background()); got != "" {
		t.Errorf("ClaudeAccountInCtx(plain) = %q", got)
	}
	// the provider's model-test callback is given the account in ctx
	oldProbe := claudeCLIProbe
	t.Cleanup(func() { claudeCLIProbe = oldProbe })
	ProbeClaudeVia(func(ctx context.Context, _, _ string) error {
		if got := ClaudeAccountInCtx(ctx); got != "probe@example.com" {
			t.Errorf("a model test's ctx names %q, want probe@example.com", got)
		}
		return nil
	})
	acct := &Account{Agent: "claude", User: "probe@example.com", token: func(context.Context) (string, error) { return "", nil }}
	if r := (Provider{ID: "claude", Account: acct}).testClaude(context.Background(), "claude-sonnet-5"); !r.OK {
		t.Errorf("model test failed: %+v", r)
	}
}

// A sign-in says where the account lands: unknown when
// claude-containers.json can't be read (T-388).
func TestClaudeSignInLogsUnknownWhenContainersUnreadable(t *testing.T) {
	claudeHome(t)
	was := claudectr.HostOK
	claudectr.HostOK = true
	t.Cleanup(func() { claudectr.HostOK = was })
	os.MkdirAll(filepath.Dir(claudectr.Path()), 0o755)
	if err := os.WriteFile(claudectr.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := captureProviderLog(t)
	logClaudeSignIn("u@example.com")
	line := providerLogLine(t, logs.String(), "claude: sign-in")
	if !strings.Contains(line, "where=unknown") {
		t.Errorf("sign-in line: %s", line)
	}
}

// providerLogLine is the one logged line holding want, failing the test
// when there is none.
func providerLogLine(t *testing.T, logs, want string) string {
	t.Helper()
	for _, l := range strings.Split(logs, "\n") {
		if strings.Contains(l, want) {
			return l
		}
	}
	t.Fatalf("no line with %q:\n%s", want, logs)
	return ""
}
