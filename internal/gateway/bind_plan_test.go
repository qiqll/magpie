package gateway

import (
	"fmt"
	"testing"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// providerPlanShares saves Settings' shares by provider and account plan,
// nil for none (T-362).
func providerPlanShares(t *testing.T, m map[string]map[string]map[string]int) {
	t.Helper()
	s := settings.Load()
	s.ProviderPlanShares = m
	if err := settings.Save(s); err != nil {
		t.Fatal(err)
	}
}

// mixTiers saves whether users of different tiers share one account (T-362).
func mixTiers(t *testing.T, on bool) {
	t.Helper()
	s := settings.Load()
	s.ProviderSharesMixTiers = on
	if err := settings.Save(s); err != nil {
		t.Fatal(err)
	}
}

// A provider's shares by account plan (T-362): two accounts on Pro and two
// on Free, the provider's tier free alone, its Free plan three to an
// account. Eight free users bind, each account its own: the Pro ones one
// each, the Free ones three each. Under the provider's shares alone four
// could, so the plans are what bound them.
func TestBindingSharesByAccountPlan(t *testing.T) {
	codexSignedIn(t, "b@example.com", "c@example.com", "d@example.com")
	for _, u := range []struct{ user, plan string }{
		{"me@example.com", "pro"}, {"b@example.com", "pro"},
		{"c@example.com", "free"}, {"d@example.com", "free"},
	} {
		if err := provider.SetAccountPlan("codex", u.user, u.plan); err != nil {
			t.Fatal(err)
		}
	}
	asked, _ := usersUpstream(t, nil)
	writeTiers(t, noShareTiers)
	providerShares(t, map[string]map[string]int{"codex": {"free": 1}})
	providerPlanShares(t, map[string]map[string]map[string]int{"codex": {"free": {"free": 3}}})
	s := byUser(New())
	for i := range 8 {
		if rec := tierPost(s, fmt.Sprint("u", i), "free", "hi"); rec.Code != 200 {
			t.Fatalf("u%d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	asked(true)
	on := accountsCounted(t)
	for _, a := range []struct {
		account string
		n       int
	}{{"me@example.com", 1}, {"b@example.com", 1}, {"c@example.com", 3}, {"d@example.com", 3}} {
		if on[a.account] != a.n {
			t.Fatalf("%s takes %d users, want %d: %v", a.account, on[a.account], a.n, seatsIn(t, "codex"))
		}
	}
	// a ninth free user finds every account at its own plan's share
	if rec := tierPost(s, "u8", "free", "hi"); rec.Code != 429 {
		t.Fatalf("a ninth free user: %d %s", rec.Code, rec.Body.String())
	}
	if got := asked(true); len(got) != 0 {
		t.Fatalf("a refusal asked %v", got)
	}
}

// accountsCounted is how many users of each account of provider pid the
// seats bound count, by the account's name.
func accountsCounted(t *testing.T) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, seats := range seatsIn(t, "codex") {
		for _, a := range seats {
			out[a]++
		}
	}
	return out
}

// A plan with no shares of its own follows the provider's by tier: a Plus
// account takes the provider's share, not the Free plan's (T-362), so the
// default is what it was.
func TestPlanWithoutSharesFollowsTheProviders(t *testing.T) {
	codexSignedIn(t)
	if err := provider.SetAccountPlan("codex", "me@example.com", "plus"); err != nil {
		t.Fatal(err)
	}
	asked, _ := usersUpstream(t, nil)
	writeTiers(t, noShareTiers)
	providerShares(t, map[string]map[string]int{"codex": {"free": 2}})
	providerPlanShares(t, map[string]map[string]map[string]int{"codex": {"free": {"free": 3}}})
	s := byUser(New())
	for _, u := range []string{"alice", "bob"} {
		if rec := tierPost(s, u, "free", "hi"); rec.Code != 200 {
			t.Fatalf("%s: %d %s", u, rec.Code, rec.Body.String())
		}
	}
	if rec := tierPost(s, "carol", "free", "hi"); rec.Code != 429 {
		t.Fatalf("a third free user on a plus account: %d %s", rec.Code, rec.Body.String())
	}
	asked(true)
}

// Users of different tiers may share one account only when the user says
// so (settings.ProviderSharesMixTiers, T-362): off, as by default, a Plus
// user joins no account a Free one is on; on, it does, its own tier's
// share holding.
func TestUsersOfDifferentTiersShareAnAccountWhenLet(t *testing.T) {
	codexSignedIn(t)
	asked, _ := usersUpstream(t, nil)
	writeTiers(t, noShareTiers)
	providerShares(t, map[string]map[string]int{"codex": {"free": 2, "plus": 2}})
	s := byUser(New())
	if rec := tierPost(s, "alice", "free", "hi"); rec.Code != 200 {
		t.Fatalf("alice: %d %s", rec.Code, rec.Body.String())
	}
	// off: the account is shared by users of one tier only
	if rec := tierPost(s, "bob", "plus", "hi"); rec.Code != 429 {
		t.Fatalf("plus beside free, mixing off: %d %s", rec.Code, rec.Body.String())
	}
	mixTiers(t, true)
	if rec := tierPost(s, "bob", "plus", "hi"); rec.Code != 200 {
		t.Fatalf("plus beside free, mixing on: %d %s", rec.Code, rec.Body.String())
	}
	asked(true)
	if seats := seatsIn(t, "codex"); len(seats["alice"]) != 1 || len(seats["bob"]) != 1 || seats["alice"][0] != seats["bob"][0] {
		t.Fatalf("not one account: %v", seats)
	}
}
