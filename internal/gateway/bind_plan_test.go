package gateway

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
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

// mixTiers saves whether users of different tiers share one account of
// provider pid (T-362).
func mixTiers(t *testing.T, pid string, on bool) {
	t.Helper()
	s := settings.Load()
	m := settings.MixTiers{}
	for k, v := range s.ProviderSharesMixTiers {
		if v {
			m[k] = true
		}
	}
	if on {
		m[pid] = true
	} else {
		delete(m, pid)
	}
	if len(m) == 0 {
		m = nil
	}
	s.ProviderSharesMixTiers = m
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
func TestPlanUsersOfDifferentTiersShareAnAccountWhenLet(t *testing.T) {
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
	mixTiers(t, "codex", true)
	if rec := tierPost(s, "bob", "plus", "hi"); rec.Code != 200 {
		t.Fatalf("plus beside free, mixing on: %d %s", rec.Code, rec.Body.String())
	}
	asked(true)
	if seats := seatsIn(t, "codex"); len(seats["alice"]) != 1 || len(seats["bob"]) != 1 || seats["alice"][0] != seats["bob"][0] {
		t.Fatalf("not one account: %v", seats)
	}
}

// A spare added for a user whose accounts are all out (growUser) is
// bound by its own plan's share too (T-362): two Pro accounts that take
// one free user each leave the other no room for the spare, while the
// provider's own shares, which would take any number, would have.
func TestSpareOfASpareGoesByTheAccountsPlan(t *testing.T) {
	codexSignedIn(t, "b@example.com")
	for _, u := range []string{"me@example.com", "b@example.com"} {
		if err := provider.SetAccountPlan("codex", u, "pro"); err != nil {
			t.Fatal(err)
		}
	}
	writeTiers(t, noShareTiers)
	providerShares(t, map[string]map[string]int{"codex": {"free": 0}})
	providerPlanShares(t, map[string]map[string]map[string]int{"codex": {"pro": {"free": 1}}})
	asked, _ := usersUpstream(t, nil)
	s := byUser(New())
	for _, u := range []string{"alice", "bob"} {
		if rec := tierPost(s, u, "free", "hi"); rec.Code != 200 {
			t.Fatalf("%s: %d %s", u, rec.Code, rec.Body.String())
		}
	}
	asked(true)
	// alice's account rests out of its allowance, and the other, Bob's, is
	// where a spare would go
	seats := seatsIn(t, "codex")
	if len(seats["alice"]) != 1 || len(seats["bob"]) != 1 || seats["alice"][0] == seats["bob"][0] {
		t.Fatalf("not apart: %v", seats)
	}
	acct := map[string]string{"me@example.com": "acct-1", "b@example.com": "acct-2"}[seats["alice"][0]]
	if acct == "" {
		t.Fatalf("alice on %q", seats["alice"][0])
	}
	// the backend refuses alice's account as out of its allowance (a
	// quota rest growUser adds a spare beside), and answers the other
	var mu sync.Mutex
	var tried []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		id := r.Header.Get("chatgpt-account-id")
		mu.Lock()
		tried = append(tried, id)
		mu.Unlock()
		if id == acct {
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":{"type":"usage_limit_reached","message":"The usage limit has been reached","resets_in_seconds":7200}}`)
			return
		}
		io.WriteString(w, sse(
			`data: {"type":"response.created","response":{"id":"r1","model":"gpt-5.5"}}`,
			`data: {"type":"response.output_text.delta","delta":"pong"}`,
			`data: {"type":"response.completed","response":{"id":"r1","usage":{"input_tokens":7,"output_tokens":1}}}`))
	}))
	t.Cleanup(up.Close)
	was := provider.CodexBase
	provider.CodexBase = up.URL + "/backend-api/codex"
	t.Cleanup(func() { provider.CodexBase = was })
	// the accounts as they are rebuilt read the backend now standing in
	provider.ForgetAccounts()
	if rec := tierPost(s, "alice", "free", "again"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("alice with her account out: %d %s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	got := slices.Clone(tried)
	mu.Unlock()
	for _, id := range got {
		if id != acct {
			t.Fatalf("Bob's account was asked for the spare: %v", got)
		}
	}
}

// A plan written into settings.json by hand in another spelling is the
// same plan (T-362): "PRO" and "Pro" are the account's "pro", and two
// spellings of one plan take the fewer users, never the read order's.
func TestPlanSharesNamedByHand(t *testing.T) {
	codexSignedIn(t)
	if err := provider.SetAccountPlan("codex", "me@example.com", "pro"); err != nil {
		t.Fatal(err)
	}
	writeTiers(t, noShareTiers)
	providerShares(t, map[string]map[string]int{"codex": {"free": 0}})
	providerPlanShares(t, map[string]map[string]map[string]int{"codex": {"PRO": {"free": 3}, "Pro": {"free": 1}}})
	usersUpstream(t, nil)
	s := byUser(New())
	if rec := tierPost(s, "alice", "free", "hi"); rec.Code != 200 {
		t.Fatalf("alice: %d %s", rec.Code, rec.Body.String())
	}
	// the plan's own share, the fewer of the two spellings: the account is
	// alice's alone, where the provider's would take any number
	if rec := tierPost(s, "bob", "free", "hi"); rec.Code != 429 {
		t.Fatalf("bob on a Pro account: %d %s", rec.Code, rec.Body.String())
	}
}
