package gui

import (
	"os"
	"slices"
	"testing"
)

// Antigravity keeps its built-in here (flyingfish, 2026-11-27): the
// window lists it as no deprecated built-in, so the Add sheet offers its
// tile and the Providers page says nothing of moving it, though its
// plugin is withdrawn for anyone new.
func TestAntigravityNotDeprecatedInTheWindow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	s := providersState()
	if slices.Contains(s.Movable, "antigravity") || slices.Contains(s.NoNew, "antigravity") {
		t.Fatalf("antigravity listed as deprecated: movable %v, no new %v", s.Movable, s.NoNew)
	}
	if !slices.Contains(s.Movable, "zed") {
		t.Fatalf("the deprecated built-ins aren't listed: %v", s.Movable)
	}
}
