package gateway

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/provider"
)

// A bound user's own of a group's plan keep the routing it was planned
// by (planned.routing), for leastHeldAt to spread the user's own by the
// calling key's routing as it would the group's (sync of 2026-11-27).
func TestOwnedOfKeepsTheGroupsRouting(t *testing.T) {
	seats := []userSeat{{Who: "codex@a@x", Account: "a@x"}}
	n := ownedOf(seats, "codex", planned{routing: provider.LeastUsed, grouped: true})
	if n.routing != provider.LeastUsed || !n.grouped {
		t.Fatalf("narrowed to the user's own: routing %q grouped %v", n.routing, n.grouped)
	}
}

// A pin by an account's stable id, as /v1/magpie/accounts lists it
// ("<provider>/<id>", or the id alone), names a bound user's seat as its
// email does (9b7988668): it isn't dropped as another's account. An id of
// an account that isn't the user's names none of its seats.
func TestUsersPinByStableID(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	p, err := provider.Find("codex")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, a := range p.AccountIDs() {
		ids[a.User] = a.ID
	}
	if ids["spare@example.com"] == "" || ids["me@example.com"] == "" {
		t.Fatalf("ids %v", ids)
	}
	u := &UserBound{User: "bob", seats: []userSeat{{Who: "codex@spare@example.com", Account: "spare@example.com"}}}
	for _, pin := range []string{"codex/" + ids["spare@example.com"], ids["spare@example.com"], "spare@example.com"} {
		if s, ok := u.owns(pin); !ok || s.Account != "spare@example.com" {
			t.Fatalf("pin %q: %v %v", pin, s, ok)
		}
	}
	for _, pin := range []string{"codex/" + ids["me@example.com"], "claude/" + ids["spare@example.com"]} {
		if s, ok := u.owns(pin); ok {
			t.Fatalf("pin %q names the user's seat %v", pin, s)
		}
	}
}

// A user bound afresh — its seats let go while it was idle — goes back
// to the account its conversation was answered on when that one takes it
// (stuckOn), not to the one fewest are on: the conversation goes on in
// that account's cache (the owner's decision of 2026-11-27, D4). With
// none kept, or one that isn't of the provider, the fewest's as before.
func TestFirstOfPrefersWhereTheConversationWas(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	usersUpstream(t, nil)
	s := New()
	p, err := provider.Find("codex")
	if err != nil {
		t.Fatal(err)
	}
	pool, pl := s.plan(*p, "gpt-5.5", provider.Responses)
	tier := defaultTiers.Tiers[2]
	userBinds.Lock()
	defer userBinds.Unlock()
	if err := loadUsers(); err != nil {
		t.Fatal(err)
	}
	uses := seatUsesOf("codex", defaultTiers, "bob")
	first := firstOf("codex", pool, pl, tier, bindShares{base: defaultTiers}, uses, nil, "")
	if first < 0 {
		t.Fatal("none picked")
	}
	other := "codex@spare@example.com"
	if pool[first].who() == other {
		other = "codex@me@example.com"
	}
	if i := firstOf("codex", pool, pl, tier, bindShares{base: defaultTiers}, uses, nil, other); i < 0 || pool[i].who() != other {
		t.Fatalf("conversation on %s: picked %d", other, i)
	}
	if i := firstOf("codex", pool, pl, tier, bindShares{base: defaultTiers}, uses, nil, "claude@"+other); i != first {
		t.Fatalf("a stick of another provider: picked %d, want %d", i, first)
	}
	if i := firstOf("codex", pool, pl, tier, bindShares{base: defaultTiers}, uses, map[string]string{other: "why"}, other); i < 0 || pool[i].who() == other {
		t.Fatalf("a stick to an account to be signed in again: picked %d", i)
	}
}

// Bound by user, an agent set to one key of a provider isn't held to it
// (agentHeldUnless): the user's own seats are what hold a user's request,
// and an agent held to one account would leave a second user nothing to
// bind to (the owner's decision of 2026-11-27, D2). Unbound, it is held.
func TestAgentAccountsDontHoldUsersBound(t *testing.T) {
	agentRelay(t)
	if err := provider.SetAgentAccount("relay", "claude", provider.KeyID("sk-A")); err != nil {
		t.Fatal(err)
	}
	held := func(bound bool) bool {
		var who access.Identity
		r := httptest.NewRequest("POST", "/v1/chat/completions", nil)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("Authorization", "Bearer "+TokenFor("claude"))
		agentHeldUnless(func() bool { return bound }, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			who = access.Caller(r.Context())
		})).ServeHTTP(httptest.NewRecorder(), r)
		return len(who.Accounts) > 0
	}
	if !held(false) {
		t.Fatal("unbound: the agent's request isn't held to its key")
	}
	if held(true) {
		t.Fatal("bound by user: the agent's request is held to its key")
	}
}

// Bound by user, a routing group's classifier isn't held to magpie's own
// requests' accounts (OwnAgent) either: those may be on none of the
// user's seats, and every classifier ask would find nothing to go on.
func TestClassifierNotHeldToOwnAgentBoundByUser(t *testing.T) {
	got, _ := agentRelay(t)
	if err := provider.SetAgentAccount("relay", OwnAgent, provider.KeyID("sk-B")); err != nil {
		t.Fatal(err)
	}
	ask := func(s *Server) []string {
		noRests()
		r := httptest.NewRequest("POST", "/v1/messages", nil)
		r.Header.Set(UserHeader, "alice")
		ctx := s.forUser(heldCtx(t, "codex"), r)
		s.askWaited(ctx, ctx)(access.Identity{}, "relay/m", []string{"code", "chat"}, before{}, false, "hi")
		return relayKeys(got())
	}
	if keys := ask(New()); len(keys) == 0 || slices.ContainsFunc(keys, func(k string) bool { return k != "sk-B" }) {
		t.Fatalf("unbound: the classifier went on %v, want sk-B", keys)
	}
	// the provider's other keys are taken again, as a turn spreads: one
	// of a few asks off sk-B is enough
	var seen []string
	for range 4 {
		seen = append(seen, ask(byUser(New()))...)
	}
	if !slices.ContainsFunc(seen, func(k string) bool { return k != "sk-B" }) {
		t.Fatalf("bound by user: the classifier is held to magpie's own requests' key, went on %v", seen)
	}
}
