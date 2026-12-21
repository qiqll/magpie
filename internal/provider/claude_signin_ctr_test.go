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
// the fake Claude Code that signs in as a here, and notes it was told its
// container (told). This machine's Claude Code notes it ran (ranHere).
func ctrSignInBox(t *testing.T, config string, a fakeClaudeAccount) (told, ranHere string) {
	t.Helper()
	exe := fakeClaudeLogin(t, a, "", false)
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

// A new Claude account signs in through the login shim, in a container: the
// page's code is pasted into it, the account is added, and this machine's
// Claude Code never runs. signIn "container" says so, and so does leaving it
// unset while the feature is on: an account's every operation runs in its
// own container (T-385).
func TestCtrSignInRunsInAContainer(t *testing.T) {
	for _, tc := range []struct{ name, config string }{
		{"signIn container", `{"enabled": true, "signIn": "container"}`},
		{"signIn unset", `{"enabled": true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := claudeHome(t)
			noAnthropic(t)
			forgetAccountCaches()
			told, ranHere := ctrSignInBox(t, tc.config, fakeClaudeAccount{email: "boxed@example.com", name: "Boxed", plan: "max", refresh: "sk-ant-ort01-boxed"})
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
			if _, err := os.Stat(filepath.Join(home, ".claude", ".credentials.json")); err == nil {
				t.Fatal("the sign-in landed in ~/.claude")
			}
			if _, err := os.Stat(filepath.Join(home, ".claude.json")); err == nil {
				t.Fatal("the sign-in's account landed in ~/.claude.json")
			}
			users, _ := loginUsers(Logins("claude"))
			if !strings.Contains(strings.Join(users, ","), "boxed@example.com") {
				t.Fatalf("logins %v", users)
			}
			c, err := claudectr.Load()
			if err != nil {
				t.Fatal(err)
			}
			if _, _, on := c.For(claudeAccountDir("boxed@example.com")); !on {
				t.Fatal("the signed-in account's container wasn't turned on with it")
			}
		})
	}
}

// A claude-containers.json that can't be read is the sign-in's error,
// never a sign-in on this machine; with the feature off, it runs here as
// before.
func TestCtrSignInUnreadableFileIsAnError(t *testing.T) {
	claudeHome(t)
	noAnthropic(t)
	forgetAccountCaches()
	_, ranHere := ctrSignInBox(t, `{"enabled": tru`, fakeClaudeAccount{email: "boxed@example.com", plan: "max", refresh: "sk-ant-ort01-boxed"})
	if _, err := StartSignIn("claude"); err == nil || !strings.Contains(err.Error(), "claude-containers.json") {
		t.Fatalf("an unreadable file: %v", err)
	}
	if _, err := os.Stat(ranHere); err == nil {
		t.Fatal("this machine's Claude Code ran")
	}
	if c, ok := ctrSignInCLI("", nil); !ok || c.ctr == nil {
		t.Fatal("an unreadable file let the sign-in run here")
	}
	if err := os.WriteFile(claudectr.Path(), []byte(`{"enabled": false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := ctrSignInCLI("", nil); ok {
		t.Fatal("the feature off ran the sign-in in a container")
	}
}

// A signIn value the file doesn't know is the sign-in's error, never a
// sign-in on this machine: what ties a sign-in to a container is the
// feature, and only "container" (or unset) says so (T-385).
func TestCtrSignInUnknownValueIsAnError(t *testing.T) {
	claudeHome(t)
	noAnthropic(t)
	forgetAccountCaches()
	_, ranHere := ctrSignInBox(t, `{"enabled": true, "signIn": "host"}`, fakeClaudeAccount{email: "boxed@example.com", plan: "max", refresh: "sk-ant-ort01-boxed"})
	if _, err := StartSignIn("claude"); err == nil || !strings.Contains(err.Error(), "signIn") {
		t.Fatalf("an unknown signIn: %v", err)
	}
	if _, err := os.Stat(ranHere); err == nil {
		t.Fatal("this machine's Claude Code ran")
	}
	if c, ok := ctrSignInCLI("", nil); !ok || c.ctr == nil {
		t.Fatal("an unknown signIn let the sign-in run here")
	}
}

// A Claude sign-in in a container keeps the time zone and language named
// for it (the page's) with the account: its accounts.<email> entry has
// them, so the account's container runs with the same as the sign-in's.
func TestCtrSignInKeepsItsEnvWithTheAccount(t *testing.T) {
	claudeHome(t)
	noAnthropic(t)
	forgetAccountCaches()
	ctrSignInBox(t, `{"enabled": true}`, fakeClaudeAccount{email: "env@example.com", plan: "max", refresh: "sk-ant-ort01-env"})
	st, err := StartSignInWith("claude", SignInOptions{CtrEnv: map[string]string{"TZ": "Asia/Tokyo", "LANG": "ja_JP.UTF-8"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := SubmitSignInCallback(st.ID, "the-code#st"); err != nil {
		t.Fatal(err)
	}
	if st = waitDone(t, st.ID); st.State != "done" || st.User != "env@example.com" {
		t.Fatalf("state %+v", st)
	}
	s, ok := mustConfig(t).Accounts["env@example.com"]
	if !ok || s.Env["TZ"] != "Asia/Tokyo" || s.Env["LANG"] != "ja_JP.UTF-8" {
		t.Fatalf("entry %+v (ok %v)", s, ok)
	}
}

// Signed in to again, an account's sign-in container has the settings its
// entry names (its time zone and language), as its own container will.
func TestCtrSignInOfAnAccountUsesItsEntry(t *testing.T) {
	ctrSignInBox(t, `{"enabled": true, "signIn": "container", "accounts": {"kept@example.com": {"enabled": true, "env": {"TZ": "Asia/Tokyo", "LANG": "en_US.UTF-8"}}}}`, fakeClaudeAccount{email: "kept@example.com", plan: "max", refresh: "sk-ant-ort01-kept"})
	c, ok := ctrSignInCLI("kept@example.com", nil)
	if !ok || c.ctr == nil || c.ctr.spec == nil {
		t.Fatalf("a known account's sign-in: %v", c)
	}
	if got := c.ctr.spec.Spec.Env["TZ"]; got != "Asia/Tokyo" {
		t.Fatalf("TZ %q, want the entry's Asia/Tokyo", got)
	}
	anon, ok := ctrSignInCLI("", nil)
	if !ok || anon.ctr == nil || anon.ctr.spec == nil {
		t.Fatal("a new account's sign-in")
	}
	if got := anon.ctr.spec.Spec.Env["TZ"]; got == "Asia/Tokyo" {
		t.Fatalf("a new account's sign-in took another account's TZ: %q", got)
	}
}
