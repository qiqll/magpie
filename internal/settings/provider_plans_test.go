package settings

import (
	"maps"
	"slices"
	"testing"
)

// T-362: a provider's plan types are its own setting, seeded with the
// ones magpie knows; a plan named by its account that none lists is kept
// as it is. A plan's shares are kept by the plan's lower-cased name, a
// share out of range refused.
func TestProviderPlansAndShares(t *testing.T) {
	if got := ProviderPlanDefaults("claude"); !slices.Contains(got, "max") || !slices.Contains(got, "team") {
		t.Fatalf("claude's plans %v", got)
	}
	if got := ProviderPlanDefaults("nothing"); got != nil {
		t.Fatalf("an unknown provider's plans %v", got)
	}
	s := Settings{ProviderPlans: map[string][]string{"claude": {"Free", "Pro"}}}
	if got := s.PlansOf("claude"); !slices.Equal(got, []string{"Free", "Pro"}) {
		t.Fatalf("the user's plans %v", got)
	}
	if got := s.PlansOf("codex"); !slices.Contains(got, "plus") {
		t.Fatalf("a provider not named follows its vendor's: %v", got)
	}
	// a custom plan is kept as it is typed, once whatever the case
	if got := NormalPlans([]string{" Pro ", "pro", "Team‮Plus", "", "Max"}); !slices.Equal(got, []string{"Pro", "Team Plus", "Max"}) {
		t.Fatalf("plans kept %v", got)
	}
	if PlanKey("  Pro Plus ") != "pro plus" || PlanKey("") != "" {
		t.Fatalf("plan keys %q %q", PlanKey("  Pro Plus "), PlanKey(""))
	}
	// a plan named twice takes the fewer users, 0 the most; out of range
	// and empty are refused
	got, err := NormalPlanShares(map[string]map[string]int{
		"Pro":   {"free": 3, "plus": 0},
		"pro":   {"free": 2},
		" Team": {"free": 1},
	})
	if err != nil || !maps.Equal(got["pro"], map[string]int{"free": 2, "plus": 0}) || !maps.Equal(got["team"], map[string]int{"free": 1}) {
		t.Fatalf("%v %v", got, err)
	}
	for _, in := range []map[string]map[string]int{
		{"pro": {"free": -1}},
		{"pro": {"free": ShareMost + 1}},
		{"  ": {"free": 1}},
	} {
		if _, err := NormalPlanShares(in); err == nil {
			t.Fatalf("%v was taken", in)
		}
	}
}
