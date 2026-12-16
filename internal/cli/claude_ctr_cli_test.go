package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/claudectr"
	"github.com/yetone/magpie/internal/provider"
)

// enable turns the feature and the account on, keeping what else the file
// says; disable with an email turns that account off, without one the
// feature; a value that is a flag is refused.
func TestClaudeCtrEnableDisable(t *testing.T) {
	t.Cleanup(func() { _ = os.Remove(claudectr.Path()) })
	if err := claudectr.Save(claudectr.Config{Image: "img:1", Defaults: claudectr.Spec{Hostname: "box"}}); err != nil {
		t.Fatal(err)
	}
	if err := claudeCtrCmd([]string{"enable", "A@x.io"}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join("claude-accounts", claudectr.AccountKey("a@x.io"))
	c, err := claudectr.Load()
	if err != nil {
		t.Fatal(err)
	}
	if s, _, on := c.For(dir); !on || c.Image != "img:1" || s.Hostname != "box" {
		t.Fatalf("after enable: %v %+v", on, c)
	}
	if err := claudeCtrCmd([]string{"disable", "a@x.io"}); err != nil {
		t.Fatal(err)
	}
	if c, _ = claudectr.Load(); func() bool { _, _, on := c.For(dir); return on }() || !c.Enabled {
		t.Fatalf("after disable a@x.io: %+v", c)
	}
	if err := claudeCtrCmd([]string{"enable", "a@x.io"}); err != nil {
		t.Fatal(err)
	}
	if err := claudeCtrCmd([]string{"disable"}); err != nil {
		t.Fatal(err)
	}
	if c, _ = claudectr.Load(); c.Enabled {
		t.Fatalf("after disable: %+v", c)
	}
	for _, bad := range [][]string{{"enable"}, {"enable", "--help@x"}, {"recreate"}, {"image"}, {"tools"}, {"nope"}} {
		if err := claudeCtrCmd(bad); err == nil || !strings.Contains(err.Error(), "usage: magpie claude-ctr") {
			t.Errorf("%v: %v", bad, err)
		}
	}
}

// A Team seat's entry is named by its whole name ("me@x · Acme"): disable
// by its email alone turns that entry off, rather than adding a second one
// and saying it did while the seat's runs stay in its container (T-372).
func TestClaudeCtrSeatByItsEmail(t *testing.T) {
	t.Cleanup(func() { _ = os.Remove(claudectr.Path()) })
	const seat = "Me@x.io · Acme"
	on := true
	if err := claudectr.Save(claudectr.Config{Enabled: true, Accounts: map[string]claudectr.Spec{seat: {Enabled: &on}}}); err != nil {
		t.Fatal(err)
	}
	if err := claudeCtrCmd([]string{"disable", "me@x.io"}); err != nil {
		t.Fatal(err)
	}
	c, err := claudectr.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, on := c.For(filepath.Join("claude-accounts", claudectr.AccountKey(seat))); on {
		t.Fatalf("the seat's container is still on: %+v", c.Accounts)
	}
	if len(c.Accounts) != 1 {
		t.Fatalf("entries %+v", c.Accounts)
	}
	// two seats of one email: which is meant is unknown, and nothing is
	// changed rather than a new entry made and a success printed
	if err := claudectr.Save(claudectr.Config{Enabled: true, Accounts: map[string]claudectr.Spec{seat: {Enabled: &on}, "Me@x.io · Beta": {Enabled: &on}}}); err != nil {
		t.Fatal(err)
	}
	if err := claudeCtrCmd([]string{"disable", "me@x.io"}); err == nil || !strings.Contains(err.Error(), "Me@x.io · Beta") {
		t.Fatalf("two seats of one email: %v", err)
	}
	if c, err = claudectr.Load(); err != nil || len(c.Accounts) != 2 {
		t.Fatalf("entries %+v, %v", c.Accounts, err)
	}
}

// claudeCtrTestHome is a home of this test's own, Claude Code signed in to
// own there ("" for none), and the accounts read afresh after it.
func claudeCtrTestHome(t *testing.T, own string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("MAGPIE_NO_ACCOUNTS", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	if own != "" {
		write := func(path string, v any) {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		write(filepath.Join(home, ".claude", ".credentials.json"), map[string]any{
			"claudeAiOauth": map[string]any{
				"accessToken": "sk-ant-oat01-own", "refreshToken": "sk-ant-ort01-own",
				"expiresAt": time.Now().Add(time.Hour).UnixMilli(), "subscriptionType": "max",
				"scopes": []string{"user:inference", "user:profile"},
			},
		})
		write(filepath.Join(home, ".claude.json"), map[string]any{"oauthAccount": map[string]any{"emailAddress": own}})
	}
	provider.ForgetAccounts()
	t.Cleanup(provider.ForgetAccounts)
	return home
}

// claudeCtrOut is what `magpie claude-ctr status` printed.
func claudeCtrOut(t *testing.T) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() { b, _ := io.ReadAll(r); done <- string(b) }()
	err = claudeCtrStatus()
	w.Close()
	os.Stdout = old
	out := <-done
	r.Close()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// An account Claude Code itself is signed in to in ~/.claude, whose entry
// in claude-containers.json was left on before the containers were
// (T-383): its runs are on this machine, and status says so rather than
// naming a container that is never made.
func TestClaudeCtrStatusSaysClaudeCodeOwnRunsHere(t *testing.T) {
	claudeCtrTestHome(t, "own@example.com")
	on := true
	c := claudectr.Config{Enabled: true, SignIn: "container",
		Accounts: map[string]claudectr.Spec{"own@example.com": {Enabled: &on}}}
	if err := claudectr.Save(c); err != nil {
		t.Fatal(err)
	}
	out := claudeCtrOut(t)
	if !strings.Contains(out, "own@example.com  Claude Code itself is signed in to it: runs on this machine") {
		t.Errorf("status: %q", out)
	}
	if strings.Contains(out, "not made yet") || strings.Contains(out, claudectr.ContainerOf(c, "own@example.com").Name) {
		t.Errorf("status still named a container: %q", out)
	}
}

// `magpie claude-ctr enable` on that account is refused with the two steps
// that make it magpie's own, and changes neither claude-containers.json nor
// the sign-in in ~/.claude (T-383).
func TestClaudeCtrEnableRefusesClaudeCodesOwn(t *testing.T) {
	home := claudeCtrTestHome(t, "own@example.com")
	off := false
	if err := claudectr.Save(claudectr.Config{Image: "img:1", Accounts: map[string]claudectr.Spec{"own@example.com": {Enabled: &off}}}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(claudectr.Path())
	if err != nil {
		t.Fatal(err)
	}
	credPath := filepath.Join(home, ".claude", ".credentials.json")
	cred, err := os.ReadFile(credPath)
	if err != nil {
		t.Fatal(err)
	}
	err = claudeCtrCmd([]string{"enable", "own@example.com"})
	if err == nil || !strings.Contains(err.Error(), "sign Claude Code out of it first") || !strings.Contains(err.Error(), "signIn: container") {
		t.Fatalf("enable of Claude Code's own sign-in: %v", err)
	}
	if after, err := os.ReadFile(claudectr.Path()); err != nil || !bytes.Equal(before, after) {
		t.Errorf("claude-containers.json changed: %q, %v", after, err)
	}
	if after, err := os.ReadFile(credPath); err != nil || !bytes.Equal(cred, after) {
		t.Errorf("Claude Code's sign-in changed, %v", err)
	}
	// the entry is the user's to turn off still
	if err := claudeCtrCmd([]string{"disable", "own@example.com"}); err != nil {
		t.Fatal(err)
	}
}

// An entry whose account was signed out or removed since runs nothing
// anywhere: status says no such account any more and how to take the entry
// away, not a container that is never made (T-383).
func TestClaudeCtrStatusSaysAnEntrysAccountIsGone(t *testing.T) {
	claudeCtrTestHome(t, "")
	on := true
	c := claudectr.Config{Enabled: true, Accounts: map[string]claudectr.Spec{"gone@example.com": {Enabled: &on}}}
	if err := claudectr.Save(c); err != nil {
		t.Fatal(err)
	}
	out := claudeCtrOut(t)
	if !strings.Contains(out, "gone@example.com  no such account any more") ||
		!strings.Contains(out, `magpie claude-ctr disable "gone@example.com"`) {
		t.Errorf("status: %q", out)
	}
	if strings.Contains(out, "not made yet") || strings.Contains(out, claudectr.ContainerOf(c, "gone@example.com").Name) {
		t.Errorf("status still named a container: %q", out)
	}
}
