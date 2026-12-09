package provider

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/claudectr"
	"github.com/yetone/magpie/internal/testenv"
)

// ctrSignInBox has claude-containers.json say sign-ins run in a container,
// with docker, the tools and the login shim stood in: the shim (shim) runs
// the fake Claude Code here, and notes it was told its container (told).
// This machine's Claude Code notes it ran (ranHere).
func ctrSignInBox(t *testing.T, config string) (told, ranHere string) {
	t.Helper()
	exe := fakeClaudeLogin(t, fakeClaudeAccount{email: "boxed@example.com", name: "Boxed", plan: "max", refresh: "sk-ant-ort01-boxed"}, "", false)
	dir := t.TempDir()
	told, ranHere = filepath.Join(dir, "told"), filepath.Join(dir, "ran-here")
	host := filepath.Join(dir, "host-claude")
	testenv.Program(t, host, "#!/bin/sh\ntouch '"+ranHere+"'\nexit 1\n")
	claudeExecutable = func() string { return host }
	testenv.Program(t, filepath.Join(dir, "docker"), "#!/bin/sh\ncase \"$1\" in info) echo 'Debian GNU/Linux 13 6.12' ;; network) printf 'true 172.30.0.1 \\n0123456789abcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd \\n' ;; esac\n")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	was, wasFirewall := claudectr.HostOK, claudectr.Firewall
	claudectr.HostOK = true
	// this computer's firewall is left alone: the fence's rules are
	// claudectr's tests'
	claudectr.Firewall = func(context.Context, claudectr.NetNS, claudectr.FenceOp) error { return nil }
	t.Cleanup(func() { claudectr.HostOK, claudectr.Firewall = was, wasFirewall })
	testenv.Program(t, filepath.Join(claudectr.ToolsDir(), "claude", "2.1.10", "claude"), "#!/bin/sh\n")
	if err := os.MkdirAll(filepath.Dir(claudectr.Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudectr.Path(), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(claudectr.Path()) })
	shim := filepath.Join(dir, "shim")
	testenv.Program(t, shim, `#!/bin/sh
[ "$1" = `+claudectr.LoginCommand+` ] && [ "$2" = -- ] || exit 9
shift 2
env | grep -q '^`+claudectr.LoginEnv+`=' && touch '`+told+`'
exec '`+exe+`' "$@"
`)
	wasShim := ctrLoginShim
	ctrLoginShim = shim
	t.Cleanup(func() { ctrLoginShim = wasShim })
	return told, ranHere
}

// With signIn "container", a new Claude account signs in through the login
// shim, in a container: the page's code is pasted into it, the account is
// added, and this machine's Claude Code never runs.
func TestCtrSignInRunsInAContainer(t *testing.T) {
	claudeHome(t)
	noAnthropic(t)
	forgetAccountCaches()
	told, ranHere := ctrSignInBox(t, `{"enabled": true, "signIn": "container"}`)
	st, err := StartSignIn("claude")
	if err != nil {
		t.Fatal(err)
	}
	if !st.PasteCode || st.PasteCallback {
		t.Fatalf("a sign-in in a container pastes the page's code: %+v", st)
	}
	if err := SubmitSignInCallback(st.ID, "the-code#st"); err != nil {
		t.Fatal(err)
	}
	if st = waitDone(t, st.ID); st.State != "done" || st.User != "boxed@example.com" {
		t.Fatalf("state %+v", st)
	}
	if _, err := os.Stat(told); err != nil {
		t.Fatal("the login shim wasn't told its container")
	}
	if _, err := os.Stat(ranHere); err == nil {
		t.Fatal("this machine's Claude Code ran")
	}
	users, _ := loginUsers(Logins("claude"))
	if !strings.Contains(strings.Join(users, ","), "boxed@example.com") {
		t.Fatalf("logins %v", users)
	}
}

// A claude-containers.json that can't be read is the sign-in's error,
// never a sign-in on this machine; with signIn unset, it runs here as
// before.
func TestCtrSignInUnreadableFileIsAnError(t *testing.T) {
	claudeHome(t)
	noAnthropic(t)
	forgetAccountCaches()
	_, ranHere := ctrSignInBox(t, `{"enabled": tru`)
	if _, err := StartSignIn("claude"); err == nil || !strings.Contains(err.Error(), "claude-containers.json") {
		t.Fatalf("an unreadable file: %v", err)
	}
	if _, err := os.Stat(ranHere); err == nil {
		t.Fatal("this machine's Claude Code ran")
	}
	if c, ok := ctrSignInCLI(); !ok || c.ctr == nil {
		t.Fatal("an unreadable file let the sign-in run here")
	}
	if err := os.WriteFile(claudectr.Path(), []byte(`{"enabled": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := ctrSignInCLI(); ok {
		t.Fatal("a sign-in in a container unasked")
	}
}
