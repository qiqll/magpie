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
