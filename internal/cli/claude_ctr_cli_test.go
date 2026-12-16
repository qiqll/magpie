package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/claudectr"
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
