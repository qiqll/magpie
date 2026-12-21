package provider

// A Claude account signed in while the accounts' containers are on
// (claudectr) is magpie's own, run in its container: not Claude Code's
// own sign-in in ~/.claude, which runs on this machine, in no container.
// The account signed in before the containers were on, or with them off,
// is Claude Code's own as before.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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
// never Claude Code's own sign-in, its sign-in in a one-off container and
// its container turned on with it (T-385).
func TestClaudeFirstSignInWithContainersOnIsMagpiesOwn(t *testing.T) {
	claudeHome(t)
	noAnthropic(t)
	forgetAccountCaches()
	_, ranHere := ctrSignInBox(t, `{"enabled": true}`, fakeClaudeAccount{email: "first@example.com", plan: "max", refresh: "sk-ant-ort01-first"})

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
	if _, err := os.Stat(ranHere); err == nil {
		t.Fatal("this machine's Claude Code ran")
	}
	if claudeCodeOwnCredential() {
		t.Fatal("Claude Code's own sign-in in ~/.claude was written")
	}
	if !ctrEntryOn(t, "first@example.com") {
		t.Fatalf("the account's container is not on: %+v", mustConfig(t))
	}
}

// With the containers off, a first sign-in is Claude Code's own as before:
// the state `magpie claude-ctr disable` leaves, an entry still on in the
// file included.
func TestClaudeFirstSignInWithContainersOffIsClaudeCodesOwn(t *testing.T) {
	claudeHome(t)
	noAnthropic(t)
	forgetAccountCaches()
	ctrContainers(t, `{"enabled": false, "accounts": {"own@example.com": {"enabled": true}}}`)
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
	if c := mustConfig(t); c.Accounts["own@example.com"].Enabled == nil || !*c.Accounts["own@example.com"].Enabled {
		t.Fatalf("the user's own entry was changed: %+v", c.Accounts)
	}
}

// An account whose entry the user turned off keeps it off: the sign-in is
// magpie's own still, and its runs stay where the file says.
func TestClaudeSignInKeepsTheContainersOwnSetting(t *testing.T) {
	claudeHome(t)
	noAnthropic(t)
	forgetAccountCaches()
	ctrSignInBox(t, `{"enabled": true, "accounts": {"kept@example.com": {"enabled": false}}}`, fakeClaudeAccount{email: "kept@example.com", plan: "max", refresh: "sk-ant-ort01-kept"})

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

// With the containers on, Claude Code itself is not signed in to an
// account whose runs are in its own container: that would run them on this
// machine. With its entry off, it is signed in as any other saved account.
func TestClaudeSwitchToAContainerAccountIsRefused(t *testing.T) {
	home := claudeHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	noAnthropic(t)
	claudeSignIn(t, home, time.Now().Add(time.Hour))
	writeFile(t, filepath.Join(home, ".claude.json"), map[string]any{"oauthAccount": map[string]any{"emailAddress": "own@example.com"}})
	ctrContainers(t, `{"enabled": true, "accounts": {"boxed@example.com": {"enabled": true}}}`)
	far := time.Now().Add(24 * time.Hour).UnixMilli()
	writeFile(t, loginsPath(), []map[string]any{
		{"agent": "claude", "user": "boxed@example.com", "plan": "max", "on": true, "seen": time.Now().Add(-time.Hour).UTC(),
			"profile": map[string]any{"emailAddress": "boxed@example.com"},
			"auth":    map[string]any{"claudeAiOauth": map[string]any{"accessToken": "tok-boxed", "refreshToken": "r-boxed", "expiresAt": far}}},
	})
	ForgetAccounts()
	err := SwitchLogin("claude", "boxed@example.com")
	if err == nil || !strings.Contains(err.Error(), "runs in its own container") {
		t.Fatalf("a switch to a container account: %v", err)
	}
	if u := InUseLogin("claude"); u != "own@example.com" {
		t.Fatalf("Claude Code moved to %q", u)
	}
	// its entry off, the switch is a switch again
	off := false
	if err := claudectr.Update(func(c *claudectr.Config) error {
		c.Accounts["boxed@example.com"] = claudectr.Spec{Enabled: &off}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ForgetAccounts()
	if err := SwitchLogin("claude", "boxed@example.com"); err != nil {
		t.Fatal(err)
	}
	if u := InUseLogin("claude"); u != "boxed@example.com" {
		t.Fatalf("Claude Code on %q", u)
	}
}

// With the containers off, a saved account's sign-in writes nothing to the
// file: not the empty one a feature never turned on would leave, and not
// over the bytes the user has. A second account is the case that goes
// through the account's own entry (the first is Claude Code's own).
func TestClaudeSecondSignInWithContainersOffWritesNothing(t *testing.T) {
	home := claudeHome(t)
	noAnthropic(t)
	claudeSignIn(t, home, time.Now().Add(time.Hour))
	writeFile(t, filepath.Join(home, ".claude.json"), map[string]any{"oauthAccount": map[string]any{"emailAddress": "own@example.com"}})
	forgetAccountCaches()
	const kept = `{"enabled": false, "image": "kept:1"}`
	ctrContainers(t, kept)
	fakeClaudeLogin(t, fakeClaudeAccount{email: "second@example.com", plan: "max", refresh: "sk-ant-ort01-second"}, "", false)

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
	if b, err := os.ReadFile(claudectr.Path()); err != nil || string(b) != kept {
		t.Fatalf("the file was written: %q, %v", b, err)
	}
}

// A seat of the account's email is another account: the sign-in turns on
// an entry of its own, not the seat's.
func TestClaudeSignInWithAContainersSeatOfItsEmail(t *testing.T) {
	claudeHome(t)
	noAnthropic(t)
	forgetAccountCaches()
	ctrSignInBox(t, `{"enabled": true, "accounts": {"me@x.io · Acme": {"enabled": true}}}`, fakeClaudeAccount{email: "me@x.io", plan: "pro", refresh: "sk-ant-ort01-me"})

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
	c := mustConfig(t)
	if _, ok := c.Accounts["me@x.io"]; !ok || !ctrEntryOn(t, "me@x.io") {
		t.Fatalf("the account's own entry wasn't turned on: %+v", c.Accounts)
	}
}

// Claude Code is not signed in to a container account while the file can't
// be read either: where its runs go is unknown, never off.
func TestClaudeSwitchWithAContainersFileThatCantBeReadIsRefused(t *testing.T) {
	home := claudeHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	noAnthropic(t)
	claudeSignIn(t, home, time.Now().Add(time.Hour))
	writeFile(t, filepath.Join(home, ".claude.json"), map[string]any{"oauthAccount": map[string]any{"emailAddress": "own@example.com"}})
	ctrContainers(t, `{"enabled": tru`)
	far := time.Now().Add(24 * time.Hour).UnixMilli()
	writeFile(t, loginsPath(), []map[string]any{
		{"agent": "claude", "user": "boxed@example.com", "plan": "max", "on": true, "seen": time.Now().Add(-time.Hour).UTC(),
			"profile": map[string]any{"emailAddress": "boxed@example.com"},
			"auth":    map[string]any{"claudeAiOauth": map[string]any{"accessToken": "tok-boxed", "refreshToken": "r-boxed", "expiresAt": far}}},
	})
	ForgetAccounts()
	err := SwitchLogin("claude", "boxed@example.com")
	if err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("a switch with the file unreadable: %v", err)
	}
	if u := InUseLogin("claude"); u != "own@example.com" {
		t.Fatalf("Claude Code moved to %q", u)
	}
	if _, err := os.Stat(claudeAccountDir("boxed@example.com")); err == nil {
		t.Fatal("the account's folder was made")
	}
}

// A file that can't be read writes nothing and saves no account: the
// sign-in that would have turned its container on fails instead.
func TestClaudeCtrTakeWritesNothingOnAFileThatCantBeRead(t *testing.T) {
	claudeHome(t)
	const bad = `{"enabled": tru`
	ctrContainers(t, bad)
	if _, err := claudeCtrTake("x@example.com", nil); err == nil || !strings.Contains(err.Error(), "claude-containers.json") {
		t.Fatalf("an unreadable file: %v", err)
	}
	if b, err := os.ReadFile(claudectr.Path()); err != nil || string(b) != bad {
		t.Fatalf("the file was written: %q, %v", b, err)
	}
}

// signedInOwn writes Claude Code's own sign-in in home, as plan's account
// with acct's profile: what ~/.claude holds on this machine.
func signedInOwn(t *testing.T, home, plan string, acct map[string]any) {
	t.Helper()
	writeFile(t, filepath.Join(home, ".claude", ".credentials.json"), map[string]any{
		"claudeAiOauth": map[string]any{
			"accessToken": "sk-ant-oat01-own", "refreshToken": "sk-ant-ort01-own",
			"expiresAt": time.Now().Add(time.Hour).UnixMilli(), "subscriptionType": plan,
			"scopes": []string{"user:inference", "user:profile"},
		},
	})
	writeFile(t, filepath.Join(home, ".claude.json"), map[string]any{"oauthAccount": acct})
}

// ClaudeAccountHere tells an entry of claude-containers.json what its
// account is now (T-383): Claude Code's own sign-in in ~/.claude, one magpie
// saved, or one gone since — and nothing at all when the saved accounts
// can't be read.
func TestClaudeAccountHereSaysOwnSavedOrGone(t *testing.T) {
	home := claudeHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	signedInOwn(t, home, "max", map[string]any{"emailAddress": "own@example.com"})
	far := time.Now().Add(24 * time.Hour).UnixMilli()
	writeFile(t, loginsPath(), []map[string]any{
		{"agent": "claude", "user": "saved@example.com", "plan": "max", "on": true, "seen": time.Now().Add(-time.Hour).UTC(),
			"profile": map[string]any{"emailAddress": "saved@example.com"},
			"auth":    map[string]any{"claudeAiOauth": map[string]any{"accessToken": "tok-saved", "refreshToken": "r-saved", "expiresAt": far}}},
	})
	ForgetAccounts()

	if !ClaudeCodeOwn("own@example.com") || !ClaudeCodeOwn("OWN@EXAMPLE.COM") {
		t.Error("Claude Code's own sign-in not told by its email")
	}
	if ClaudeCodeOwn("saved@example.com") {
		t.Error("a saved account was called Claude Code's own")
	}
	if own, _, known := ClaudeAccountHere("own@example.com"); !own || !known {
		t.Errorf("own: own %v, known %v", own, known)
	}
	if own, saved, known := ClaudeAccountHere("saved@example.com"); own || !saved || !known {
		t.Errorf("saved: own %v, saved %v, known %v", own, saved, known)
	}
	if own, saved, known := ClaudeAccountHere("gone@example.com"); own || saved || !known {
		t.Errorf("gone: own %v, saved %v, known %v", own, saved, known)
	}
	// a file that can't be read says nothing about an account missing from it:
	// nothing was read before it (zeroed_1505_test's reset), so there is no
	// last good list to keep
	if err := os.WriteFile(loginsPath(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	lastLoginsMu.Lock()
	lastLogins, loginsKnown = nil, false
	lastLoginsMu.Unlock()
	forgetAccountCaches()
	if own, saved, known := ClaudeAccountHere("gone@example.com"); own || saved || known {
		t.Errorf("an unread logins.json still told: own %v, saved %v, known %v", own, saved, known)
	}
}

// Claude Code's own sign-in is named whole from its profile: a Team seat
// ("me@x.io · Acme") is the account in ~/.claude, not the email alone.
func TestClaudeCodeOwnNamesASeatWhole(t *testing.T) {
	home := claudeHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	signedInOwn(t, home, "team", map[string]any{"emailAddress": "me@x.io", "organizationName": "Acme"})
	ForgetAccounts()

	if !ClaudeCodeOwn("me@x.io · Acme") {
		t.Error("Claude Code's own seat not told by its whole name")
	}
	if ClaudeCodeOwn("me@x.io") {
		t.Error("the email alone named the seat")
	}
	if own, _, known := ClaudeAccountHere("me@x.io · Acme"); !own || !known {
		t.Errorf("own: own %v, known %v", own, known)
	}
}

// A sign-in that names no account — no profile, and no `claude` to ask
// (isolate leaves none) — leaves Claude Code's own sign-in unknown, never
// signed out: no entry is called gone on it (T-383).
func TestClaudeAccountHereUnreadIsUnknown(t *testing.T) {
	home := claudeHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	ForgetAccounts()
	// no sign-in at all: known, and none of Claude's accounts
	if own, saved, known := ClaudeAccountHere("gone@example.com"); own || saved || !known {
		t.Errorf("signed out: own %v, saved %v, known %v", own, saved, known)
	}
	if ClaudeCodeSignedInUnknown() {
		t.Error("no sign-in at all read as one that couldn't be read")
	}
	writeFile(t, filepath.Join(home, ".claude", ".credentials.json"), map[string]any{
		"claudeAiOauth": map[string]any{
			"accessToken": "sk-ant-oat01-nobody", "refreshToken": "sk-ant-ort01-nobody",
			"expiresAt": time.Now().Add(time.Hour).UnixMilli(), "subscriptionType": "max",
		},
	})
	ForgetAccounts()
	if !ClaudeCodeSignedInUnknown() {
		t.Error("a sign-in nobody can be named from read as signed out")
	}
	if own, saved, known := ClaudeAccountHere("gone@example.com"); own || saved || known {
		t.Errorf("unread: own %v, saved %v, known %v", own, saved, known)
	}
}

// Removing a Claude account tells its container to go at once, never
// under logins.json's lock (T-387). A first sign-in, with no folder made
// yet, has had no container and asks docker nothing.
func TestForgetClaudeDirRemovesItsContainerAfterLoginsLock(t *testing.T) {
	claudeHome(t)
	ctrContainers(t, `{"enabled": true}`)
	var mu sync.Mutex
	var got []string
	was := claudeCtrRemove
	claudeCtrRemove = func(user string) {
		mu.Lock()
		defer mu.Unlock()
		// loginsMu let go: another taker gets it at once
		free := make(chan struct{})
		go func() {
			loginsMu.Lock()
			loginsMu.Unlock()
			close(free)
		}()
		select {
		case <-free:
		case <-time.After(5 * time.Second):
			t.Errorf("%s: docker asked under loginsMu", user)
		}
		got = append(got, user)
	}
	t.Cleanup(func() { claudeCtrRemove = was })
	u := "gone@example.com"
	if err := writeLogins([]savedLogin{{Agent: "claude", User: u, Auth: []byte(`{"accessToken":"a"}`)}}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(claudeAccountDir(u), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ForgetLogin("claude", u); err != nil {
		t.Fatal(err)
	}
	claudeCtrsRemoving.Wait()
	if len(got) != 1 || got[0] != u {
		t.Fatalf("containers removed %q, want [%s]", got, u)
	}
	if _, err := os.Stat(claudeAccountDir(u)); !os.IsNotExist(err) {
		t.Fatalf("its directory is still there: %v", err)
	}

	got = nil
	forgetClaudeDir("never@example.com")
	claudeCtrsRemove()
	claudeCtrsRemoving.Wait()
	if len(got) != 0 {
		t.Fatalf("a folder never made asked docker for %q", got)
	}
}

// ClaudeCtrAccountDead says an account that can serve no run now — its
// sign-in lapsed (has to be made again), the user marked it banned or
// disabled, or it rests after Anthropic answered authentication_failed —
// so Reconcile stops its container. One that can serve, one not saved,
// and a logins.json that can't be read are not dead: nothing is stopped
// on a guess.
func TestClaudeCtrAccountDead(t *testing.T) {
	claudeHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	far := time.Now().Add(24 * time.Hour).UnixMilli()
	auth := map[string]any{"claudeAiOauth": map[string]any{"accessToken": "tok", "refreshToken": "r", "expiresAt": far}}
	acct := func(user string, extra map[string]any) map[string]any {
		m := map[string]any{"agent": "claude", "user": user, "plan": "max", "on": true,
			"seen": time.Now().Add(-time.Hour).UTC(), "auth": auth}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	writeFile(t, loginsPath(), []map[string]any{
		acct("ok@example.com", nil),
		acct("lapsed@example.com", map[string]any{"lapsed": "Claude Code could not authenticate this account; sign in again in magpie"}),
		acct("banned@example.com", map[string]any{"banned": true}),
		acct("disabled@example.com", map[string]any{"disabled": true}),
		acct("resting@example.com", map[string]any{"authFailedAt": time.Now().Add(-time.Hour).UTC()}),
		acct("seat@example.com · Acme", map[string]any{"disabled": true}),
		// a setup-token account has no OAuth sign-in, and serves
		{"agent": "claude", "user": "Claude setup-token 1a2b", "seen": time.Now().Add(-time.Hour).UTC(),
			"auth": map[string]any{"setupToken": "sk-ant-oat01-x"}},
		// refused on a credential it has since been signed in past
		acct("renewed@example.com", map[string]any{"lapsed": "Claude Code could not authenticate this account; sign in again in magpie", "refused": "an-older-credential"}),
	})
	ForgetAccounts()
	for _, c := range []struct {
		user string
		dead bool
	}{
		{"ok@example.com", false}, {"OK@EXAMPLE.COM", false},
		{"lapsed@example.com", true}, {"banned@example.com", true}, {"disabled@example.com", true},
		{"resting@example.com", true}, {"seat@example.com · Acme", true}, {"seat@example.com", false},
		{"Claude setup-token 1a2b", false}, {"renewed@example.com", false},
		{"unknown@example.com", false}, {"", false},
	} {
		if got := ClaudeCtrAccountDead(c.user); got != c.dead {
			t.Errorf("%q: dead %v, want %v", c.user, got, c.dead)
		}
	}
	// a file that can't be read, with nothing read before it (no last good
	// list to keep), says nothing: none is dead
	if err := os.WriteFile(loginsPath(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	lastLoginsMu.Lock()
	lastLogins, loginsKnown = nil, false
	lastLoginsMu.Unlock()
	forgetAccountCaches()
	for _, u := range []string{"lapsed@example.com", "banned@example.com", "disabled@example.com"} {
		if ClaudeCtrAccountDead(u) {
			t.Errorf("an unread logins.json said %s can serve nothing", u)
		}
	}
}

// An area's import never touches the owner's claude-containers.json, and
// its error never carries the account's name (T-388 review): with the file
// unreadable, the import still saves the account as the area's.
func TestClaudeAreaImportLeavesTheOwnersContainersFile(t *testing.T) {
	claudeHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	noAnthropic(t)
	const bad = `{"enabled": tru`
	ctrContainers(t, bad)
	auth, err := json.Marshal(map[string]any{"claudeAiOauth": map[string]any{
		"accessToken": "tok-area", "refreshToken": "r-area",
		"expiresAt": time.Now().Add(time.Hour).UnixMilli(), "subscriptionType": "max",
	}})
	if err != nil {
		t.Fatal(err)
	}
	l := savedLogin{Agent: "claude", User: "area@example.com", Plan: "max", Auth: auth}
	if _, _, err := addLoginWith(l, true, func(string) error { return nil }, nil); err != nil {
		t.Fatalf("area import: %v", err)
	}
	if b, err := os.ReadFile(claudectr.Path()); err != nil || string(b) != bad {
		t.Fatalf("the owner's file changed: %q, %v", b, err)
	}
}

// A Team seat ("me@x.io · Acme") and the personal account of its email are
// two accounts: an entry naming the seat is not told it is the personal
// one (T-383 review).
func TestClaudeAccountHereKeepsSeatAndPersonalApart(t *testing.T) {
	claudeHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	far := time.Now().Add(24 * time.Hour).UnixMilli()
	writeFile(t, loginsPath(), []map[string]any{
		{"agent": "claude", "user": "me@x.io", "plan": "max", "on": true, "seen": time.Now().Add(-time.Hour).UTC(),
			"profile": map[string]any{"emailAddress": "me@x.io"},
			"auth":    map[string]any{"claudeAiOauth": map[string]any{"accessToken": "tok-me", "refreshToken": "r-me", "expiresAt": far}}},
	})
	ForgetAccounts()
	if own, saved, known := ClaudeAccountHere("me@x.io · Acme"); own || saved || !known {
		t.Errorf("a seat entry matched the personal account: own %v, saved %v, known %v", own, saved, known)
	}
	if own, saved, known := ClaudeAccountHere("me@x.io"); own || !saved || !known {
		t.Errorf("the personal account: own %v, saved %v, known %v", own, saved, known)
	}
}

// claudeCtrTake writes the settings a sign-in in a container named for the
// account into its entry, and merges them into one the file already names,
// the rest of that entry kept.
func TestClaudeCtrTakeKeepsTheSignInsEnv(t *testing.T) {
	ctrContainers(t, `{"enabled": true, "accounts": {"kept@example.com": {"enabled": true, "hostname": "mbp"}}}`)
	if _, err := claudeCtrTake("new@example.com", map[string]string{"TZ": "Asia/Tokyo", "LANG": "ja_JP.UTF-8"}); err != nil {
		t.Fatal(err)
	}
	if _, err := claudeCtrTake("kept@example.com", map[string]string{"TZ": "Europe/Berlin"}); err != nil {
		t.Fatal(err)
	}
	c := mustConfig(t)
	if s := c.Accounts["new@example.com"]; s.Enabled == nil || !*s.Enabled || s.Env["TZ"] != "Asia/Tokyo" || s.Env["LANG"] != "ja_JP.UTF-8" {
		t.Fatalf("new account's entry %+v", s)
	}
	if s := c.Accounts["kept@example.com"]; s.Hostname != "mbp" || s.Env["TZ"] != "Europe/Berlin" {
		t.Fatalf("kept account's entry %+v", s)
	}
	if _, err := claudeCtrTake("plain@example.com", nil); err != nil {
		t.Fatal(err)
	}
	if s := mustConfig(t).Accounts["plain@example.com"]; s.Enabled == nil || len(s.Env) != 0 {
		t.Fatalf("an account with no env named: %+v", s)
	}
}
