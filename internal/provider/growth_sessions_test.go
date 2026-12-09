package provider

// A growth policy's sessions cap (T-335) is the most conversations it
// holds one account to at once. It is the ramp-up's: an account the
// policy still holds the windows of, by its own pick or its
// subscription's, is capped; one past its ramp-up, one it let go of (a
// skipped ramp-up), one with a cap of its own, or one under Off is not,
// and a policy with none never is.

import (
	"testing"
	"time"

	"github.com/yetone/magpie/internal/settings"
)

func TestGrowthSessionsCapOnlyWhileRamping(t *testing.T) {
	firstUsedFixture(t, 2*24*time.Hour) // added two days ago: on its day 2
	three := 3
	growthDefault(t, "nocap",
		settings.GrowthPolicy{ID: "withcap", Name: "With a cap", Kind: settings.GrowthRamp, Start: 50, Days: 30, Sessions: &three},
		settings.GrowthPolicy{ID: "nocap", Name: "No cap", Kind: settings.GrowthRamp, Start: 50, Days: 30})
	if !SessionsCapped() {
		t.Fatal("a policy holds a cap, and SessionsCapped says none")
	}
	p, err := Find("codex")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if n := p.SessionsCap("new@example.com", now); n != 0 {
		t.Fatalf("the default has no cap: %d", n)
	}
	if err := SetGrowthPolicy("codex", "withcap"); err != nil {
		t.Fatal(err)
	}
	if n := p.SessionsCap("new@example.com", now); n != 3 {
		t.Fatalf("on its day 2, capped at %d, want 3", n)
	}
	// the account's own cap holds it, the policy's cap with it: it is
	// held by its own share, not the ramp-up
	if err := SetAccountCap("codex", "new@example.com", 40); err != nil {
		t.Fatal(err)
	}
	if n := p.SessionsCap("new@example.com", now); n != 0 {
		t.Fatalf("a cap of its own: %d, want none", n)
	}
	if err := SetAccountCap("codex", "new@example.com", 0); err != nil {
		t.Fatal(err)
	}
	// past its ramp-up the windows are its own, and it takes
	// conversations as any other account does
	addedAgo(t, "codex", "new@example.com", 40*24*time.Hour)
	if n := p.SessionsCap("new@example.com", now); n != 0 {
		t.Fatalf("40 days on, 30-day ramp done: %d, want none", n)
	}
	addedAgo(t, "codex", "new@example.com", 2*24*time.Hour)
	if err := SetGrowthPolicy("codex", settings.GrowthNone); err != nil {
		t.Fatal(err)
	}
	if n := p.SessionsCap("new@example.com", now); n != 0 {
		t.Fatalf("Off: %d, want none", n)
	}
	if err := SetGrowthPolicy("codex", "withcap"); err != nil {
		t.Fatal(err)
	}
	if err := SkipGrowth("codex", "new@example.com"); err != nil {
		t.Fatal(err)
	}
	if n := p.SessionsCap("new@example.com", now); n != 0 {
		t.Fatalf("ramp-up skipped: %d, want none", n)
	}
	// a magpie with no policy holding one counts nothing
	growthDefault(t, "")
	if SessionsCapped() {
		t.Fatal("no policy holds a cap, and SessionsCapped says one does")
	}
}
