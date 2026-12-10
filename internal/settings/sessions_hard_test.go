package settings

// The hard number of conversations a subscription account runs at once
// (Settings.SessionsHard, T-346): 1 to GrowthSessionsMost, or none. Unset
// reads as none, so every account behaves as before; a value saved reads
// back, and is left out of settings.json again once taken off.

import (
	"os"
	"strings"
	"testing"
)

func TestSessionsHardCap(t *testing.T) {
	if g := (Settings{}).SessionsHardCap(); g != 0 {
		t.Fatalf("unset reads as %d, want none", g)
	}
	zero := 0
	if g := (Settings{SessionsHard: &zero}).SessionsHardCap(); g != 0 {
		t.Fatalf("0 reads as %d, want none", g)
	}
	three := 3
	if g := (Settings{SessionsHard: &three}).SessionsHardCap(); g != 3 {
		t.Fatalf("3 reads as %d", g)
	}
	most := GrowthSessionsMost
	if g := (Settings{SessionsHard: &most}).SessionsHardCap(); g != GrowthSessionsMost {
		t.Fatalf("%d reads as %d", GrowthSessionsMost, g)
	}
	// a file written by hand may hold a number past the most: it is held
	// there, never taken for a cap larger than the setting's own
	over := GrowthSessionsMost + 10
	if g := (Settings{SessionsHard: &over}).SessionsHardCap(); g != GrowthSessionsMost {
		t.Fatalf("%d reads as %d, want %d", over, g, GrowthSessionsMost)
	}

	growthHome(t)
	s := Load()
	s.SessionsHard = &three
	if err := Save(s); err != nil {
		t.Fatal(err)
	}
	if g := Load().SessionsHardCap(); g != 3 {
		t.Fatalf("saved 3, read back %d", g)
	}
	if b, err := os.ReadFile(Path()); err != nil || !strings.Contains(string(b), `"sessionsHard": 3`) {
		t.Fatalf("settings.json: %s %v", b, err)
	}
	// taken off, it is none again and settings.json says nothing of it:
	// not a 0 a later page would show as a cap
	s = Load()
	s.SessionsHard = nil
	if err := Save(s); err != nil {
		t.Fatal(err)
	}
	if g := Load().SessionsHardCap(); g != 0 {
		t.Fatalf("taken off, read back %d", g)
	}
	if b, err := os.ReadFile(Path()); err != nil || strings.Contains(string(b), `"sessionsHard"`) {
		t.Fatalf("settings.json: %s %v", b, err)
	}
}
