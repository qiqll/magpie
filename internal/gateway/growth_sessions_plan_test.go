package gateway

// A growth policy's conversations at once by plan type (T-366): an
// account of a plan the policy names is held to that number, as hard as
// the policy's own Sessions (T-356), and one of a plan it doesn't follows
// Sessions. Two accounts of different plans each stop at their own cap,
// neither held by the other's, and with both there the next conversation is
// refused with 429, never served over a cap.

import (
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// growthSessionsByPlan makes a policy holding each account to n
// conversations at once (nil: none) by its plan type, a 30-day ramp so
// every account the test signs in is still ramping up.
func growthSessionsByPlan(t *testing.T, n *int, byPlan map[string]int) {
	t.Helper()
	if err := settings.EditGrowth(func([]settings.GrowthPolicy, string) ([]settings.GrowthPolicy, string, error) {
		return []settings.GrowthPolicy{{ID: "plans", Name: "By plan", Kind: settings.GrowthRamp, Start: 50, Days: 30, Sessions: n, SessionsByPlan: byPlan}}, "plans", nil
	}); err != nil {
		t.Fatal(err)
	}
}

// sessionsPlans signs two Codex accounts in, me on plan pro and spare on
// free, both ramping up, and holds the gateway to Ordered routing with a
// backend that answers.
func sessionsPlans(t *testing.T) *resetBackend {
	t.Helper()
	codexSignedIn(t, "spare@example.com")
	for _, u := range []struct{ user, plan string }{{"me@example.com", "pro"}, {"spare@example.com", "free"}} {
		if err := provider.SetAccountPlan("codex", u.user, u.plan); err != nil {
			t.Fatal(err)
		}
	}
	growthDefault(t)
	b := newResetBackend(t)
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthUsage(t, map[string]float64{"me@example.com": 10, "spare@example.com": 10}, nil)
	// spare is signed in with no day added (provider.All writes none), which
	// the policy reads as an account from before and holds to no cap; used
	// 24 hours ago it is ramping up and held, as me is by its sign-in
	usedAgo(t, "codex", "spare@example.com", 24*time.Hour)
	return b
}

// The pro account is held to 1 and the free one to 2, with no Sessions of
// the policy's own: the first conversation runs on pro, the next two on
// free, and the fourth is refused with both at their own caps.
func TestGrowthSessionsCapByPlanHoldsEachAtItsOwn(t *testing.T) {
	b := sessionsPlans(t)
	growthSessionsByPlan(t, nil, map[string]int{"pro": 1, "free": 2})
	now := time.Now()
	for _, c := range []struct {
		user string
		want int
	}{{"me@example.com", 1}, {"spare@example.com", 2}} {
		if n := (provider.Provider{ID: "codex"}).SessionsCap(c.user, now); n != c.want {
			t.Fatalf("%s's cap: %d, want %d", c.user, n, c.want)
		}
	}
	for _, c := range []struct {
		said string
		want string
	}{
		{"one", "acct-1"},   // pro, at 1
		{"two", "acct-2"},   // pro full, free at 1 of 2
		{"three", "acct-2"}, // free at 2
	} {
		if got := sessionsTried(t, b, sessionsBody(c.said, false)); got != c.want {
			t.Fatalf("%s: tried %s, want %s", c.said, got, c.want)
		}
	}
	b.mu.Lock()
	b.tried = nil
	b.mu.Unlock()
	code, body := sessionsPost(t, sessionsBody("four", false))
	if code != 429 || !strings.Contains(body, "as many conversations at once as it may") {
		t.Fatalf("both at their own caps: %d %s", code, body)
	}
	if tried, _ := b.seen(); tried != "" {
		t.Fatalf("the refused conversation was tried on %s", tried)
	}
}

// A plan the policy doesn't name follows its Sessions: free is held to 1
// as before T-366, pro to the 2 the policy names, and neither's cap moves
// the other's.
func TestGrowthSessionsCapByPlanLeavesAnUnnamedPlanThePolicys(t *testing.T) {
	b := sessionsPlans(t)
	one := 1
	growthSessionsByPlan(t, &one, map[string]int{"pro": 2})
	for _, c := range []struct {
		said string
		want string
	}{
		{"one", "acct-1"},   // pro, at 1 of the 2 the policy names
		{"two", "acct-1"},   // pro at 2
		{"three", "acct-2"}, // pro full, free at the policy's 1
	} {
		if got := sessionsTried(t, b, sessionsBody(c.said, false)); got != c.want {
			t.Fatalf("%s: tried %s, want %s", c.said, got, c.want)
		}
	}
	b.mu.Lock()
	b.tried = nil
	b.mu.Unlock()
	if code, body := sessionsPost(t, sessionsBody("four", false)); code != 429 {
		t.Fatalf("both at their caps: %d %s", code, body)
	}
}
