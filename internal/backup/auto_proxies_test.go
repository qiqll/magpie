package backup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/settings"
)

// T-110: a saved proxy may hold a password, and an automatic backup
// isn't sealed: the password is left out of it. The proxy itself rides
// with the providers that name it as "@id" (upstream's 58fb07095), its
// password only when their keys do, which an automatic backup's never are.
func TestAutoBackupLeavesOutSavedProxies(t *testing.T) {
	autoHome(t)
	s := settings.Load()
	s.Proxies = []settings.NamedProxy{{ID: "pxhome", Name: "Home", URL: "10.0.0.9:3128", User: "user", Pass: "saved-SYNTHETIC-pass"}}
	if err := settings.Save(s); err != nil {
		t.Fatal(err)
	}
	b, err := AutoTick(context.Background(), t0, "test")
	if err != nil || b == nil {
		t.Fatal(b, err)
	}
	data, err := os.ReadFile(filepath.Join(AutoDefaultDir(), b.Name))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "SYNTHETIC") {
		t.Fatal("a saved proxy's password is in the backup")
	}
	if !strings.Contains(string(data), `"pxhome"`) {
		t.Fatal("the saved proxy the providers name isn't in the backup")
	}
}
