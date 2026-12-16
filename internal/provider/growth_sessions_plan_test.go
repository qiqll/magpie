package provider

// A growth policy's conversations at once by plan type (T-366): an
// account of a plan the policy names is held to that number, one of a plan
// it doesn't follows the policy's Sessions, and one whose plan is unknown
// follows it too, as every account did before. The plan is the user's own
// (AccountPlans, T-362) or, when they set none, the one its agent says.

import (
	"testing"
	"time"

	"github.com/yetone/magpie/internal/settings"
)

func TestGrowthSessionsCapByPlan(t *testing.T) {
	firstUsedFixture(t, 2*24*time.Hour) // added two days ago: on its day 2
	growthDefault(t, "byplan",
		settings.GrowthPolicy{ID: "byplan", Name: "By plan", Kind: settings.GrowthRamp, Start: 50, Days: 30,
			SessionsByPlan: map[string]int{"pro": 1, "max": 5}})
	if !SessionsCapped() {
		t.Fatal("a policy holds caps by plan, and SessionsCapped says none")
	}
	p, err := Find("codex")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// no plan known, and the policy names no Sessions: no cap
	if n := p.SessionsCap("new@example.com", now); n != 0 {
		t.Fatalf("an unknown plan with no Sessions: %d, want none", n)
	}
	for _, c := range []struct {
		plan string
		want int
	}{
		{"Pro", 1}, // the user's own plan, read as PlanKey
		{"max", 5},
		{"free", 0}, // a plan it doesn't name follows Sessions, which is none
	} {
		if err := SetAccountPlan("codex", "new@example.com", c.plan); err != nil {
			t.Fatal(err)
		}
		if n := p.SessionsCap("new@example.com", now); n != c.want {
			t.Errorf("%s: capped at %d, want %d", c.plan, n, c.want)
		}
	}
	// a policy with both: an account of a plan it names takes that one, one
	// of another follows Sessions, as it was before T-366
	three := 3
	growthDefault(t, "both",
		settings.GrowthPolicy{ID: "both", Name: "Both", Kind: settings.GrowthRamp, Start: 50, Days: 30,
			Sessions: &three, SessionsByPlan: map[string]int{"pro": 1}})
	if err := SetAccountPlan("codex", "new@example.com", "pro"); err != nil {
		t.Fatal(err)
	}
	if n := p.SessionsCap("new@example.com", now); n != 1 {
		t.Fatalf("pro, named: %d, want 1", n)
	}
	if err := SetAccountPlan("codex", "new@example.com", "free"); err != nil {
		t.Fatal(err)
	}
	if n := p.SessionsCap("new@example.com", now); n != 3 {
		t.Fatalf("free, not named: %d, want the policy's 3", n)
	}
	// with none of the user's own, the plan its agent says is the one asked
	if err := SetAccountPlan("codex", "new@example.com", ""); err != nil {
		t.Fatal(err)
	}
	said := p
	said.Account = &Account{User: "new@example.com", Plan: "pro"}
	if n := said.SessionsCap("new@example.com", now); n != 1 {
		t.Fatalf("its agent says pro: %d, want 1", n)
	}
	said.Account.Plan = "free"
	if n := said.SessionsCap("new@example.com", now); n != 3 {
		t.Fatalf("its agent says free: %d, want the policy's 3", n)
	}
	// an account past its ramp-up is held by nothing, by plan or not
	addedAgo(t, "codex", "new@example.com", 40*24*time.Hour)
	if n := said.SessionsCap("new@example.com", now); n != 0 {
		t.Fatalf("40 days on, 30-day ramp done: %d, want none", n)
	}
	// a magpie with no policy holding one counts nothing
	growthDefault(t, "")
	if SessionsCapped() {
		t.Fatal("no policy holds a cap, and SessionsCapped says one does")
	}
}
