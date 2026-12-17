package settings

// A growth policy's conversations at once, by plan type (T-366): an
// account of a plan the policy names is held to that number, and one of a
// plan it doesn't follows the policy's Sessions, as every account did
// before. Each is 1 to GrowthSessionsMost (0 refused, not "no cap"), a
// plan type is named once, and the map is saved, read back and left out of
// settings.json while it is none.

import (
	"os"
	"strings"
	"testing"
)

func TestGrowthSessionsFor(t *testing.T) {
	three := 3
	p := GrowthPolicy{Sessions: &three, SessionsByPlan: map[string]int{"pro": 1, "max": 5}}
	for _, c := range []struct {
		plan string
		want int
	}{
		{"pro", 1},
		{"Pro", 1}, // a plan is read by PlanKey
		{" pro ", 1},
		{"max", 5},
		{"free", 3}, // not named: the policy's
		{"", 3},     // no plan known: the policy's
		{"custom", 3},
	} {
		if got := p.SessionsFor("codex", c.plan); got != c.want {
			t.Errorf("%q at once: %d, want %d", c.plan, got, c.want)
		}
	}
	// a number a hand-written settings.json holds outside 1 to 100 is no
	// number of its own: the account follows Sessions, never no cap
	for _, bad := range []int{0, -1, GrowthSessionsMost + 1} {
		if got := (GrowthPolicy{Sessions: &three, SessionsByPlan: map[string]int{"pro": bad}}).SessionsFor("codex", "pro"); got != 3 {
			t.Errorf("pro at %d read as %d, want the policy's 3", bad, got)
		}
	}
	// two spellings of one plan, written by hand, read the same each time:
	// the least key's
	twice := GrowthPolicy{SessionsByPlan: map[string]int{"Pro": 1, "PRO": 5}}
	for range 20 {
		if got := twice.SessionsFor("codex", "pro"); got != 5 {
			t.Fatalf("Pro and PRO read %d, want PRO's 5", got)
		}
	}
	// a plan named alone holds while Sessions is none
	byPlan := GrowthPolicy{SessionsByPlan: map[string]int{"pro": 2}}
	if got := byPlan.SessionsFor("codex", "pro"); got != 2 {
		t.Fatalf("a plan alone: %d, want 2", got)
	}
	if got := byPlan.SessionsFor("codex", "free"); got != 0 {
		t.Fatalf("a plan it doesn't name, no Sessions: %d, want none", got)
	}
	if !byPlan.HoldsSessions() {
		t.Fatal("a plan's own limit, and HoldsSessions says none")
	}
	if (GrowthPolicy{}).HoldsSessions() {
		t.Fatal("no cap, and HoldsSessions says one does")
	}
}

func TestGrowthSessionsByPlanChecked(t *testing.T) {
	ok := []GrowthPolicy{
		{ID: "r", Name: "R", Kind: GrowthRamp, Start: 50, Days: 14, SessionsByPlan: map[string]int{"pro": 1}},
		{ID: "r", Name: "R", Kind: GrowthRamp, Start: 50, Days: 14, SessionsByPlan: map[string]int{"pro": GrowthSessionsMost}},
		{ID: "r", Name: "R", Kind: GrowthRamp, Start: 50, Days: 14},
	}
	for i, p := range ok {
		if err := CheckGrowthShape(p); err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
	}
	bad := []struct {
		name string
		m    map[string]int
		code string
	}{
		{"0 at once", map[string]int{"pro": 0}, "sessions_plan"},
		{"-1 at once", map[string]int{"pro": -1}, "sessions_plan"},
		{"past the most", map[string]int{"pro": GrowthSessionsMost + 1}, "sessions_plan"},
		{"no plan", map[string]int{" ": 1}, "sessions_plan_name"},
		{"a plan too long", map[string]int{strings.Repeat("p", ProviderPlanMost+1): 1}, "sessions_plan_long"},
		{"a plan twice", map[string]int{"Pro": 1, "pro": 2}, "sessions_plan_twice"},
	}
	for _, c := range bad {
		err := CheckGrowthShape(GrowthPolicy{ID: "r", Name: "R", Kind: GrowthRamp, Start: 50, Days: 14, SessionsByPlan: c.m})
		ge, _ := err.(*GrowthError)
		if ge == nil || ge.Code != c.code {
			t.Errorf("%s: %v, want %s", c.name, err, c.code)
			continue
		}
		if ge.Msg == "" {
			t.Errorf("%s: refused with no message", c.name)
		}
	}
	// a refused save says the plan and the number, not only the policy
	ge, _ := CheckGrowthShape(GrowthPolicy{ID: "r", Name: "R", Kind: GrowthRamp, Start: 50, Days: 14, SessionsByPlan: map[string]int{"pro": 0}}).(*GrowthError)
	if ge == nil || ge.Vals["plan"] != "pro" || ge.Vals["got"] != "0" {
		t.Fatalf("refused: %+v", ge)
	}
}

func TestGrowthSessionsByPlanSaved(t *testing.T) {
	growthHome(t)
	if err := EditGrowth(func([]GrowthPolicy, string) ([]GrowthPolicy, string, error) {
		return []GrowthPolicy{{ID: "few", Name: "Few at once", Kind: GrowthRamp, Start: 50, Days: 14, SessionsByPlan: map[string]int{"Pro": 1, "max": 2}}}, "few", nil
	}); err != nil {
		t.Fatal(err)
	}
	g := Load().GrowthInEffect()
	if g.SessionsFor("codex", "pro") != 1 || g.SessionsFor("codex", "max") != 2 {
		t.Fatalf("saved and read back %+v", g)
	}
	b, err := os.ReadFile(Path())
	if err != nil || !strings.Contains(string(b), `"sessionsByPlan"`) || !strings.Contains(string(b), `"pro": 1`) {
		t.Fatalf("settings.json: %s %v", b, err)
	}
	// the page reads a copy: changing it changes nothing saved
	all := Load().GrowthPoliciesAll()
	for _, p := range all {
		if p.ID == "few" {
			p.SessionsByPlan["pro"] = 9
		}
	}
	if g := Load().GrowthInEffect(); g.SessionsFor("codex", "pro") != 1 {
		t.Fatalf("a copy changed what is saved: %+v", g.SessionsByPlan)
	}
	// a save with 0 at once is refused, not kept as no cap
	err = EditGrowth(func([]GrowthPolicy, string) ([]GrowthPolicy, string, error) {
		return []GrowthPolicy{{ID: "few", Name: "Few at once", Kind: GrowthRamp, Start: 50, Days: 14, SessionsByPlan: map[string]int{"pro": 0}}}, "few", nil
	})
	if ge, _ := err.(*GrowthError); ge == nil || ge.Code != "sessions_plan" || ge.Vals["plan"] != "pro" {
		t.Fatalf("0 at once saved as %v", err)
	}
	if g := Load().GrowthInEffect(); g.SessionsFor("codex", "pro") != 1 {
		t.Fatalf("a refused save changed what is kept: %+v", g.SessionsByPlan)
	}
	// two spellings of one plan are refused too, not merged into one
	err = EditGrowth(func([]GrowthPolicy, string) ([]GrowthPolicy, string, error) {
		return []GrowthPolicy{{ID: "few", Name: "Few at once", Kind: GrowthRamp, Start: 50, Days: 14, SessionsByPlan: map[string]int{"Pro": 1, "pro": 2}}}, "few", nil
	})
	if ge, _ := err.(*GrowthError); ge == nil || ge.Code != "sessions_plan_twice" {
		t.Fatalf("two spellings of one plan saved as %v", err)
	}
	// removed, it is left out of settings.json and reads as none
	if err := EditGrowth(func([]GrowthPolicy, string) ([]GrowthPolicy, string, error) {
		return []GrowthPolicy{{ID: "few", Name: "Few at once", Kind: GrowthRamp, Start: 50, Days: 14}}, "few", nil
	}); err != nil {
		t.Fatal(err)
	}
	if g := Load().GrowthInEffect(); g.SessionsByPlan != nil || g.SessionsFor("codex", "pro") != 0 {
		t.Fatalf("removed, read back %+v", g)
	}
	if b, err := os.ReadFile(Path()); err != nil || strings.Contains(string(b), `"sessionsByPlan"`) {
		t.Fatalf("settings.json: %s %v", b, err)
	}
}

// T-377: a limit by plan names its provider too, so Claude's pro and
// Codex's pro are apart; one the policy names for no provider (the
// spelling before T-377) holds for every provider until that provider's
// plan names one.
func TestGrowthSessionsForProvider(t *testing.T) {
	three := 3
	p := GrowthPolicy{Sessions: &three, SessionsByPlan: map[string]int{
		"claude/pro": 1, "codex/pro": 2,
	}}
	for _, c := range []struct {
		provider, plan string
		want           int
	}{
		{"claude", "pro", 1},
		{"claude", "Pro", 1},
		{"codex", "pro", 2},
		{"claude", "max", 3}, // not named: the policy's
		{"codex", "max", 3},
		{"gemini", "pro", 3}, // no limit of its own: the policy's
		{"", "pro", 3},       // no provider named: none of the provider keys
	} {
		if got := p.SessionsFor(c.provider, c.plan); got != c.want {
			t.Errorf("%s/%s at once: %d, want %d", c.provider, c.plan, got, c.want)
		}
	}
	// the spelling before T-377 holds for every provider, and a provider's
	// own limit takes its place there and nowhere else
	legacy := GrowthPolicy{SessionsByPlan: map[string]int{"pro": 4, "codex/pro": 1}}
	if got := legacy.SessionsFor("claude", "pro"); got != 4 {
		t.Errorf("claude pro with the plan alone named: %d, want 4", got)
	}
	if got := legacy.SessionsFor("codex", "pro"); got != 1 {
		t.Errorf("codex pro with its own limit: %d, want 1", got)
	}
	// written in other spellings, read the same
	mixed := GrowthPolicy{SessionsByPlan: map[string]int{"Codex/Pro": 2}}
	if got := mixed.SessionsFor("codex", "pro"); got != 2 {
		t.Errorf("Codex/Pro read as %d, want 2", got)
	}
	// a provider key with no plan, or a plan with no provider after "/"
	for _, bad := range []map[string]int{{"codex/": 1}, {"/pro": 1}} {
		err := CheckGrowthShape(GrowthPolicy{ID: "r", Name: "R", Kind: GrowthRamp, Start: 50, Days: 14, SessionsByPlan: bad})
		if ge, _ := err.(*GrowthError); ge == nil || ge.Code != "sessions_plan_name" {
			t.Errorf("%v: %v, want sessions_plan_name", bad, err)
		}
	}
	// two spellings of one provider's plan are one plan named twice
	err := CheckGrowthShape(GrowthPolicy{ID: "r", Name: "R", Kind: GrowthRamp, Start: 50, Days: 14, SessionsByPlan: map[string]int{"Codex/Pro": 1, "codex/pro": 2}})
	if ge, _ := err.(*GrowthError); ge == nil || ge.Code != "sessions_plan_twice" {
		t.Errorf("two spellings of codex/pro: %v, want sessions_plan_twice", err)
	}
}

// A key with "/" and no provider ("/pro") is refused by a save, never
// normalized into the legacy plan-alone key that holds for every provider
// (T-377 review).
func TestGrowthSessionsPlanEmptyProviderRefused(t *testing.T) {
	ps := NormalGrowthPolicies([]GrowthPolicy{{ID: "r", Name: "R", Kind: GrowthRamp, Start: 50, Days: 14, SessionsByPlan: map[string]int{"/pro": 1}}})
	err := CheckGrowthShape(ps[0])
	if ge, _ := err.(*GrowthError); ge == nil || ge.Code != "sessions_plan_name" {
		t.Fatalf("a key with no provider: %v, want sessions_plan_name", err)
	}
}
