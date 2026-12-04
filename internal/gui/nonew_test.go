package gui

import (
	"os"
	"testing"
)

// Upstream's owner, 11-25: the built-in Antigravity had no place in the
// Add sheet for a user with no account on it, its plugin withdrawn
// (plugin.WithdrawnOf). flyingfish keeps the built-in instead (the owner,
// 2026-11-27), so it is offered as any built-in and NoNew names nothing.
func TestNoNewNamesWithdrawnBuiltins(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	// Antigravity's is the one withdrawn plugin, and flyingfish keeps its
	// built-in (2026-11-27): it is no deprecated built-in, so NoNew names
	// none (TestAntigravityNotDeprecatedInTheWindow)
	s := providersState()
	if len(s.NoNew) != 0 {
		t.Fatalf("NoNew = %q, want none (movable: %q)", s.NoNew, s.Movable)
	}
}
