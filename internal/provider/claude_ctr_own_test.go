package provider

// A Claude account signed in while the accounts' containers are on
// (claudectr) is magpie's own, run in its container: not Claude Code's
// own sign-in in ~/.claude, which runs on this machine, in no container.
// The account signed in before the containers were on, or with them off,
// is Claude Code's own as before.

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/magpie/internal/claudectr"
)

// ctrContainers writes claude-containers.json as config, the feature
// counted as running on this host whatever it is, and the file removed
// with the test.
func ctrContainers(t *testing.T, config string) {
	t.Helper()
	was := claudectr.HostOK
	claudectr.HostOK = true
	t.Cleanup(func() { claudectr.HostOK = was })
	if err := os.MkdirAll(filepath.Dir(claudectr.Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudectr.Path(), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(claudectr.Path()) })
}

// ctrEntryOn is whether the file runs email's runs in its container, as
// claudectr.StatusOf and `magpie claude-ctr status` ask it (the account's
// config directory's name is AccountKey).
func ctrEntryOn(t *testing.T, email string) bool {
	t.Helper()
	c, err := claudectr.Load()
	if err != nil {
		t.Fatal(err)
	}
	_, _, on := c.For(filepath.Join("claude-accounts", claudectr.AccountKey(email)))
	return on
}

// claudeCodeOwnCredential is Claude Code's own sign-in, if it has one.
func claudeCodeOwnCredential() bool {
	c, _, ok := claudeCredential()
	return ok && c.raw != nil
}

// A first Claude sign-in with the containers on: magpie's own account,
// never Claude Code's own sign-in, and its container turned on with it.
func TestClaudeFirstSignInWithContainersOnIsMagpiesOwn(t *testing.T) {
	claudeHome(t)
	noAnthropic(t)
	forgetAccountCaches()
	ctrContainers(t, `{"enabled": true}`)
	fakeClaudeLogin(t, fakeClaudeAccount{email: "first@example.com", plan: "max", refresh: "sk-ant-ort01-first"}, "", false)

	st, err := StartSignIn("claude")
	if err != nil {
		t.Fatal(err)
	}
	if err := SubmitSignInCallback(st.ID, "the-code#st"); err != nil {
		t.Fatal(err)
	}
	if st = waitDone(t, st.ID); st.State != "done" || st.User != "first@example.com" {
		t.Fatalf("state %+v", st)
	}
	if st.Using {
		t.Fatal("the first account in container mode was made Claude Code's own sign-in, which runs in no container")
	}
	if claudeCodeOwnCredential() {
		t.Fatal("Claude Code's own sign-in in ~/.claude was written")
	}
	if !ctrEntryOn(t, "first@example.com") {
		t.Fatalf("the account's container is not on: %+v", mustConfig(t))
	}
}

// With the containers off, a first sign-in is Claude Code's own as before:
// no file means container mode is off.
func TestClaudeFirstSignInWithContainersOffIsClaudeCodesOwn(t *testing.T) {
	claudeHome(t)
	noAnthropic(t)
	forgetAccountCaches()
	fakeClaudeLogin(t, fakeClaudeAccount{email: "own@example.com", plan: "pro", refresh: "sk-ant-ort01-own"}, "", false)

	st, err := StartSignIn("claude")
	if err != nil {
		t.Fatal(err)
	}
	if err := SubmitSignInCallback(st.ID, "the-code#st"); err != nil {
		t.Fatal(err)
	}
	if st = waitDone(t, st.ID); st.State != "done" || st.User != "own@example.com" || !st.Using {
		t.Fatalf("state %+v", st)
	}
	if !claudeCodeOwnCredential() {
		t.Fatal("the first sign-in is not Claude Code's own")
	}
}

// An account whose entry the user turned off keeps it off: the sign-in is
// magpie's own still, and its runs stay where the file says.
func TestClaudeSignInKeepsTheContainersOwnSetting(t *testing.T) {
	claudeHome(t)
	noAnthropic(t)
	forgetAccountCaches()
	ctrContainers(t, `{"enabled": true, "accounts": {"kept@example.com": {"enabled": false}}}`)
	fakeClaudeLogin(t, fakeClaudeAccount{email: "kept@example.com", plan: "max", refresh: "sk-ant-ort01-kept"}, "", false)

	st, err := StartSignIn("claude")
	if err != nil {
		t.Fatal(err)
	}
	if err := SubmitSignInCallback(st.ID, "the-code#st"); err != nil {
		t.Fatal(err)
	}
	if st = waitDone(t, st.ID); st.State != "done" || st.Using {
		t.Fatalf("state %+v", st)
	}
	if ctrEntryOn(t, "kept@example.com") {
		t.Fatal("magpie's default turned the user's own off entry on")
	}
	c := mustConfig(t)
	if len(c.Accounts) != 1 {
		t.Fatalf("accounts %+v", c.Accounts)
	}
}

// mustConfig is the test's claude-containers.json as claudectr reads it.
func mustConfig(t *testing.T) claudectr.Config {
	t.Helper()
	c, err := claudectr.Load()
	if err != nil {
		t.Fatal(err)
	}
	return c
}
