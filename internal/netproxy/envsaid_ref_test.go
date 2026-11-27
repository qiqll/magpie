package netproxy

import (
	"slices"
	"testing"

	"github.com/yetone/magpie/internal/settings"
)

// A saved proxy named by a CLI's choice is given it with its login; one
// that is gone sends the CLI to DeadProxy, said as "gone", never env's own
// proxy or none (a choice never turns into a direct connection).
func TestEnvSaidOfASavedProxy(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := settings.Save(settings.Settings{Proxies: []settings.NamedProxy{{ID: "pxone", Name: "Office", URL: "10.0.0.2:3128", User: "u", Pass: "p"}}}); err != nil {
		t.Fatal(err)
	}
	env := []string{"HTTPS_PROXY=http://10.0.0.1:1"}
	if p, s := EnvSaid("@pxone", env); p != "http://10.0.0.2:3128" || s != "own" || !slices.Contains(EnvWith("@pxone", env), "HTTPS_PROXY=http://u:p@10.0.0.2:3128") {
		t.Fatalf("a saved proxy: %q %q %q", p, s, EnvWith("@pxone", env))
	}
	if p, s := EnvSaid("@pxgone", env); p != DeadProxy || s != "gone" || !slices.Contains(EnvWith("@pxgone", env), "HTTPS_PROXY="+DeadProxy) {
		t.Fatalf("a gone one: %q %q %q", p, s, EnvWith("@pxgone", env))
	}
}
