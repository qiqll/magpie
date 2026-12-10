package provider

// The hard number of conversations every account runs at once (T-346) is
// Settings', not a growth policy's: it holds an account done ramping up,
// one whose ramp was skipped and one with a cap of its own alike. Unset,
// it is none and ruffles nothing.

import (
	"testing"

	"github.com/yetone/magpie/internal/settings"
)

func TestHardSessionsCapIsSettingsAlone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if n := HardSessionsCap(); n != 0 {
		t.Fatalf("unset reads as %d, want none", n)
	}
	three := 3
	if err := settings.Save(settings.Settings{SessionsHard: &three}); err != nil {
		t.Fatal(err)
	}
	if n := HardSessionsCap(); n != 3 {
		t.Fatalf("saved 3, read %d", n)
	}
	none := 0
	if err := settings.Save(settings.Settings{SessionsHard: &none}); err != nil {
		t.Fatal(err)
	}
	if n := HardSessionsCap(); n != 0 {
		t.Fatalf("0 reads as %d, want none", n)
	}
}
