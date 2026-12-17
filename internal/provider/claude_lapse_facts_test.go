package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/testenv"
)

// fakeClaudeStatus has `claude auth status` print status, exit 1 as a
// signed-out Claude Code does, and name the config directory it was run
// in by its base name.
func fakeClaudeStatus(t *testing.T, home, status string) {
	t.Helper()
	exe := filepath.Join(home, "claude")
	testenv.Program(t, exe, "#!/bin/sh\ncat <<'X'\n"+status+"\nX\necho \"dir: $(basename \"${CLAUDE_CONFIG_DIR:-own}\")\"\nexit 1\n")
	claudeExecutable = func() string { return exe }
}

// A saved account Anthropic refused is logged with its own folder's
// credentials file (time, size, expiry) and what `claude auth status`
// printed there, and no token of either (T-371).
func TestClaudeLapseLogsCredentialsAndAuthStatus(t *testing.T) {
	_, side := claudeAuthFixture(t, "")
	dir := claudeAccountDir(side.User)
	expires := time.Now().Add(-time.Minute).Truncate(time.Second)
	writeFile(t, filepath.Join(dir, ".credentials.json"), map[string]any{"claudeAiOauth": map[string]any{
		"accessToken": "sk-ant-oat01-dirsecretdirsecret", "refreshToken": "sk-ant-ort01-dirsecretdirsecret",
		"expiresAt": expires.UnixMilli(),
	}})
	fi, err := os.Stat(filepath.Join(dir, ".credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	fakeClaudeStatus(t, filepath.Dir(dir), `{
  "loggedIn": false,
  "authMethod": "claude.ai",
  "email": "side@example.com",
  "accessToken": "sk-ant-oat01-printedsecretprinted"
}`)
	buf := signInLog(t)
	NoteClaudeSignInFailure(side.User, ClaudeLoginVersion(side.User), "Failed to authenticate: OAuth session expired and could not be refreshed")
	logSays(t, buf,
		"sign-in: claude account side@example.com credentials at lapse: "+filepath.Join(dir, ".credentials.json")+" modified "+fi.ModTime().Format(time.RFC3339),
		" size "+strconv.FormatInt(fi.Size(), 10)+" bytes, a sign-in expiring "+expires.Format(time.RFC3339),
		`sign-in: claude account side@example.com auth status at lapse (exit 1): "{ \"loggedIn\": false,`,
		`\"email\": \"side@example.com\",`,
		"(a line left out: it may hold a secret)",
		"dir: "+filepath.Base(dir),
		"sign-in: claude account side@example.com credentials after auth status: "+filepath.Join(dir, ".credentials.json")+" modified ",
	)
	for _, secret := range []string{"dirsecret", "printedsecret", "old-access", "old-refresh"} {
		if strings.Contains(buf.String(), secret) {
			t.Fatalf("the log holds %q:\n%s", secret, buf)
		}
	}
}

// The account Claude Code itself held, gone from it: its facts are Claude
// Code's own folder's.
func TestClaudeLoggedOutLogsOwnCredentials(t *testing.T) {
	home := claudeHome(t)
	claudeSignIn(t, home, time.Now().Add(time.Hour))
	fakeClaudeStatus(t, home, `{"loggedIn": false, "authMethod": "none"}`)
	buf := signInLog(t)
	logClaudeLoggedOut([]string{"held@example.com"})
	logSays(t, buf,
		"sign-in: claude account held@example.com credentials at lapse: "+claudeCredentialsPath()+" modified ",
		", a sign-in expiring ",
		`sign-in: claude account held@example.com auth status at lapse (exit 1): "{\"loggedIn\": false, \"authMethod\": \"none\"} dir: own"`,
	)
	if strings.Contains(buf.String(), "sk-ant-") {
		t.Fatalf("the log holds a token:\n%s", buf)
	}
}

// A saved account whose own folder Claude Code emptied: its facts are
// that folder's.
func TestClaudeDirLapseLogsItsFolder(t *testing.T) {
	home := claudeHome(t)
	fakeClaudeStatus(t, home, `{"loggedIn": false}`)
	l := savedLogin{Agent: "claude", User: "dir@example.com", Lapsed: claudeAuthLapse}
	dir := claudeAccountDir(l.User)
	writeFile(t, filepath.Join(dir, ".credentials.json"), map[string]any{"claudeAiOauth": map[string]any{"accessToken": "", "refreshToken": ""}})
	buf := signInLog(t)
	claudeDirLogged("", l)()
	logSays(t, buf,
		"sign-in: claude account dir@example.com credentials at lapse: "+filepath.Join(dir, ".credentials.json")+" modified ",
		", its sign-in emptied",
		`sign-in: claude account dir@example.com auth status at lapse (exit 1): "{\"loggedIn\": false} dir: `+filepath.Base(dir)+`"`,
	)
}

// A file not there, not readable or emptied, and a Claude Code not found,
// are said as they are: unknown with why, never left out unsaid.
func TestClaudeLapseFactsUnknown(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	if got := claudeCredentialsFacts(dir); got != filepath.Join(dir, ".credentials.json")+": unknown (not there)" {
		t.Errorf("no file: %q", got)
	}
	if ask, said := claudeAuthStatusAsk("x@example.com", dir); ask != nil || said != ": unknown (no Claude Code found)" {
		t.Errorf("no Claude Code: %q", said)
	}
	// a folder where the file goes: stat'd, never read
	if err := os.Mkdir(filepath.Join(dir, ".credentials.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := claudeCredentialsFacts(dir); !strings.Contains(got, " modified ") || !strings.Contains(got, ", what it holds unknown (") {
		t.Errorf("unreadable: %q", got)
	}
	emptied := t.TempDir()
	b, _ := json.Marshal(map[string]any{"claudeAiOauth": map[string]any{"accessToken": "", "refreshToken": ""}})
	if err := os.WriteFile(filepath.Join(emptied, ".credentials.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := claudeCredentialsFacts(emptied); !strings.HasSuffix(got, ", its sign-in emptied") {
		t.Errorf("emptied: %q", got)
	}
}

// What auth status printed keeps a line that names no secret and leaves
// out one that may hold a token.
func TestClaudeStatusSafe(t *testing.T) {
	got := claudeStatusSafe([]byte("{\n  \"email\": \"me@example.com\",\n  \"refreshToken\": \"sk-ant-ort01-abcdefghijkl\",\n  \"x\": \"" + strings.Repeat("a", 48) + "\"\n}\n"))
	want := `{ "email": "me@example.com", (a line left out: it may hold a secret) (a line left out: it may hold a secret) }`
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

// The account Claude Code itself holds, refused: its facts are Claude
// Code's own folder's, not a folder of its own it never runs in.
func TestClaudeHeldLapseLogsOwnFolder(t *testing.T) {
	home := claudeHome(t)
	claudeSignIn(t, home, time.Now().Add(time.Hour))
	held := savedLogin{Agent: "claude", User: "held@example.com", Held: true,
		Auth: mustJSONRaw(t, map[string]any{"claudeAiOauth": map[string]any{"accessToken": "held-access", "refreshToken": "held-refresh"}})}
	writeFile(t, loginsPath(), []savedLogin{held})
	fakeClaudeStatus(t, home, `{"loggedIn": false}`)
	buf := signInLog(t)
	NoteClaudeSignInFailure(held.User, ClaudeLoginVersion(held.User), "Failed to authenticate: OAuth session expired and could not be refreshed")
	logSays(t, buf,
		"sign-in: claude account held@example.com credentials at lapse: "+claudeCredentialsPath()+" modified ",
		`sign-in: claude account held@example.com auth status at lapse (exit 1): "{\"loggedIn\": false} dir: own"`,
	)
}

// auth status runs as the gateway runs the account's Claude Code: through
// its proxy, its nonessential traffic off. (The fake prints the proxy
// without its scheme: a line naming an address is left out.)
func TestClaudeLapseStatusGoesThroughTheAccountsProxy(t *testing.T) {
	home := claudeHome(t)
	t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "") // magpie's, not this shell's
	if err := keepSignInProxy("claude", "px@example.com", "http://203.0.113.7:3128"); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(home, "claude")
	testenv.Program(t, exe, "#!/bin/sh\necho \"proxy=${HTTPS_PROXY#http://} quiet=$CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC\"\n")
	claudeExecutable = func() string { return exe }
	ask, said := claudeAuthStatusAsk("px@example.com", t.TempDir())
	if ask == nil {
		t.Fatalf("not asked: %q", said)
	}
	if got := ask(); got != ` (exit 0): "proxy=203.0.113.7:3128 quiet=1"` {
		t.Fatalf("got %q", got)
	}
}

// A Claude Code that doesn't answer in time is unknown, its run ended.
func TestClaudeLapseStatusNoAnswer(t *testing.T) {
	home := claudeHome(t)
	exe := filepath.Join(home, "claude")
	testenv.Program(t, exe, "#!/bin/sh\nexec sleep 30\n")
	claudeExecutable = func() string { return exe }
	was := claudeLapseStatusWait
	claudeLapseStatusWait = 100 * time.Millisecond
	t.Cleanup(func() { claudeLapseStatusWait = was })
	ask, _ := claudeAuthStatusAsk("slow@example.com", "")
	if got := ask(); got != ": unknown (no answer in 100ms)" {
		t.Fatalf("got %q", got)
	}
}
