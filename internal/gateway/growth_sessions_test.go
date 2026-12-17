package gateway

// The growth policy's sessions cap (T-335), hard since T-356: an account
// the policy holds to N conversations at once takes no new one past it. A
// new conversation starts on another account under its own cap, and with
// every account at its cap it is refused with 429, never served over it
// (before T-356 the order stood and it was). A conversation already
// answered keeps its account, a tool loop within a turn never moves, and
// with no cap set nothing changes.

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// growthSessionsDefault makes a policy holding each account to n
// conversations at once the default (nil: none), a 30-day ramp so every
// account the test signs in is still ramping up.
func growthSessionsDefault(t *testing.T, n *int) {
	t.Helper()
	if err := settings.EditGrowth(func([]settings.GrowthPolicy, string) ([]settings.GrowthPolicy, string, error) {
		return []settings.GrowthPolicy{{ID: "few", Name: "Few at once", Kind: settings.GrowthRamp, Start: 50, Days: 30, Sessions: n}}, "few", nil
	}); err != nil {
		t.Fatal(err)
	}
}

// sessionsBody is a Codex turn's body: the user said said, and with
// toolResult the turn goes on with a tool's answer (affinity: within a
// turn).
func sessionsBody(said string, toolResult bool) string {
	items := []string{`{"type":"message","role":"user","content":[{"type":"input_text","text":"` + said + `"}]}`}
	if toolResult {
		items = append(items, `{"type":"function_call_output","call_id":"c1","output":"ok"}`)
	}
	return `{"model":"gpt-5.5","stream":true,"input":[` + strings.Join(items, ",") + `]}`
}

// sessionsPost posts body to a fresh server as resetPost does.
func sessionsPost(t *testing.T, body string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", CodexPath+"/responses", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer chatgpt-token")
	req.Header.Set("chatgpt-account-id", "acct-1")
	New().Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// sessionsTried is the account the request's body was tried on, its reply
// checked to be an answer.
func sessionsTried(t *testing.T, b *resetBackend, body string) string {
	t.Helper()
	b.mu.Lock()
	b.tried = nil
	b.mu.Unlock()
	if code, got := sessionsPost(t, body); code != 200 || !strings.Contains(got, "pong") {
		t.Fatalf("%s: %d %s", body, code, got)
	}
	tried, _ := b.seen()
	return tried
}

// Two conversations are held on the first account at a cap of 2 and the
// next two start on the other; with no cap every one of them starts
// there, as routing had it before.
func TestGrowthSessionsCapStartsANewConversationElsewhere(t *testing.T) {
	for _, c := range []struct {
		name  string
		cap   *int
		tried []string
	}{
		{"capped at 2", new(2), []string{"acct-1", "acct-1", "acct-2", "acct-2"}},
		{"no cap", nil, []string{"acct-1", "acct-1", "acct-1", "acct-1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			codexSignedIn(t, "spare@example.com")
			growthDefault(t)
			b := newResetBackend(t)
			if err := provider.SetRouting("codex", provider.Ordered); err != nil {
				t.Fatal(err)
			}
			provider.All() // logins.json written with Codex's own account
			growthUsage(t, map[string]float64{"me@example.com": 10, "spare@example.com": 10}, nil)
			growthSessionsDefault(t, c.cap)
			for i, said := range []string{"one", "two", "three", "four"} {
				if got := sessionsTried(t, b, sessionsBody(said, false)); got != c.tried[i] {
					t.Fatalf("%s: tried %s, want %s", said, got, c.tried[i])
				}
			}
		})
	}
}

// An account alone takes no conversation past its policy's cap (T-356):
// with nowhere else to start, the request is refused with 429 and tried on
// no account, as the hard cap refuses it.
func TestGrowthSessionsCapRefusesPastItWithNoOtherAccount(t *testing.T) {
	codexSignedIn(t)
	growthDefault(t)
	b := newResetBackend(t)
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthSessionsDefault(t, new(1))
	if got := sessionsTried(t, b, sessionsBody("one", false)); got != "acct-1" {
		t.Fatalf("the first: tried %s, want acct-1", got)
	}
	b.mu.Lock()
	b.tried = nil
	b.mu.Unlock()
	code, body := sessionsPost(t, sessionsBody("two", false))
	if code != 429 || !strings.Contains(body, "as many conversations at once as it may") {
		t.Fatalf("the second, past the cap: %d %s", code, body)
	}
	if tried, _ := b.seen(); tried != "" {
		t.Fatalf("the refused conversation was tried on %s", tried)
	}
}

// With two accounts ramping up, each holding one conversation at a cap of
// 1, a third conversation has no account left: it is refused with 429 and
// tried on neither, never served over a cap as the order stood before
// T-356.
func TestGrowthSessionsCapRefusesWhenEveryAccountIsAtIt(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	growthDefault(t)
	b := newResetBackend(t)
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthUsage(t, map[string]float64{"me@example.com": 10, "spare@example.com": 10}, nil)
	growthSessionsDefault(t, new(1))
	// spare is signed in with no day added (provider.All writes none), which
	// the policy reads as an account from before and holds to no cap; used
	// 24 hours ago it is ramping up and held, as me is by its sign-in
	usedAgo(t, "codex", "spare@example.com", 24*time.Hour)
	for _, u := range []string{"me@example.com", "spare@example.com"} {
		if n := (provider.Provider{ID: "codex", Account: &provider.Account{User: u}}).SessionsCap(u, time.Now()); n != 1 {
			t.Fatalf("%s's cap: %d, want 1", u, n)
		}
	}
	if got := sessionsTried(t, b, sessionsBody("one", false)); got != "acct-1" {
		t.Fatalf("the first conversation: %s, want acct-1", got)
	}
	if got := sessionsTried(t, b, sessionsBody("two", false)); got != "acct-2" {
		t.Fatalf("the second conversation: %s, want acct-2", got)
	}
	b.mu.Lock()
	b.tried = nil
	b.mu.Unlock()
	code, body := sessionsPost(t, sessionsBody("three", false))
	if code != 429 || !strings.Contains(body, "as many conversations at once as it may") {
		tried, _ := b.seen()
		t.Fatalf("the third, both accounts at their cap: %d on %s: %s", code, tried, body)
	}
	if tried, _ := b.seen(); tried != "" {
		t.Fatalf("the refused conversation was tried on %s", tried)
	}
}

// A turn already under way keeps its account though another account is
// free and this one is at its cap: its vendor sealed the reasoning of the
// turn there (T-335), so a tool's answer goes on there, and only the
// conversation's next turn may start elsewhere.
func TestGrowthSessionsCapLeavesATurnUnderWay(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	growthDefault(t)
	b := newResetBackend(t)
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthUsage(t, map[string]float64{"me@example.com": 10, "spare@example.com": 10}, nil)
	growthSessionsDefault(t, new(1))
	if got := sessionsTried(t, b, sessionsBody("one", false)); got != "acct-1" {
		t.Fatalf("the first conversation: %s", got)
	}
	// the second starts on the other account: acct-1 holds one, its cap
	if got := sessionsTried(t, b, sessionsBody("two", false)); got != "acct-2" {
		t.Fatalf("the second conversation: %s", got)
	}
	// its tool's answer goes on where the turn is, though acct-1 is first
	// and free of this conversation
	if got := sessionsTried(t, b, sessionsBody("two", true)); got != "acct-2" {
		t.Fatalf("the second conversation's tool answer: %s", got)
	}
}

// A conversation whose first request is still out counts against its
// account (sticks.opening): one begun beside it, before it is answered,
// sees the cap reached and starts on the other account, and the third,
// with both at their cap, has none left. The count is taken and this one
// registered in one hold of the lock, so requests that come together
// don't all read the same empty count.
func TestGrowthSessionsCapCountsAConversationStillOut(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	growthDefault(t)
	provider.All()
	growthSessionsDefault(t, new(1))
	usedAgo(t, "codex", "spare@example.com", 24*time.Hour) // ramping up, held by the policy
	me := provider.Provider{ID: "codex", Account: &provider.Account{User: "me@example.com"}}
	spare := provider.Provider{ID: "codex", Account: &provider.Account{User: "spare@example.com"}}
	cs := []candidate{{p: me, model: "gpt-5.5", rest: "codex@me@example.com"}, {p: spare, model: "gpt-5.5", rest: "codex@spare@example.com"}}
	t.Cleanup(func() {
		sticks.Lock()
		for _, k := range []string{"t335|a", "t335|b", "t335|c"} {
			delete(sticks.opening, k)
			delete(sticks.m, k)
		}
		sticks.Unlock()
	})
	who := func(cs []candidate) (out []string) {
		for _, c := range cs {
			out = append(out, c.who())
		}
		return out
	}
	if got, _, _ := hardCapLeft("t335|a", cs, planned{order: []Weighed{{}, {}}}, 0); !slices.Equal(who(got), []string{"codex@me@example.com", "codex@spare@example.com"}) {
		t.Fatalf("the first conversation: %v", who(got))
	}
	if got, _, _ := hardCapLeft("t335|b", cs, planned{order: []Weighed{{}, {}}}, 0); !slices.Equal(who(got), []string{"codex@spare@example.com"}) {
		t.Fatalf("the second conversation: %v", who(got))
	}
	if got, _, _ := hardCapLeft("t335|c", cs, planned{order: []Weighed{{}, {}}}, 0); len(got) != 0 {
		t.Fatalf("the third conversation, both at their cap: %v", who(got))
	}
}

// A planned order shorter than the candidates holds them to their caps all
// the same (T-375): an account already at its cap is left out, never let
// through as if it had none.
func TestGrowthSessionsCapWithShortPlannedOrder(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	growthDefault(t)
	provider.All()
	growthSessionsDefault(t, new(1))
	usedAgo(t, "codex", "spare@example.com", 24*time.Hour)
	me := provider.Provider{ID: "codex", Account: &provider.Account{User: "me@example.com"}}
	spare := provider.Provider{ID: "codex", Account: &provider.Account{User: "spare@example.com"}}
	cs := []candidate{{p: me, model: "gpt-5.5", rest: "codex@me@example.com"}, {p: spare, model: "gpt-5.5", rest: "codex@spare@example.com"}}
	t.Cleanup(func() {
		sticks.Lock()
		for _, k := range []string{"t375|a", "t375|b"} {
			delete(sticks.opening, k)
			delete(sticks.m, k)
		}
		sticks.Unlock()
	})
	who := func(cs []candidate) (out []string) {
		for _, c := range cs {
			out = append(out, c.who())
		}
		return out
	}
	if got, _, _ := hardCapLeft("t375|a", cs, planned{}, 0); !slices.Equal(who(got), []string{"codex@me@example.com", "codex@spare@example.com"}) {
		t.Fatalf("a short order, the first: %v", who(got))
	}
	if got, _, _ := hardCapLeft("t375|b", cs, planned{}, 0); !slices.Equal(who(got), []string{"codex@spare@example.com"}) {
		t.Fatalf("a short order, the second: %v", who(got))
	}
}

// A subagent's first request goes with its lead, never off it: it is part
// of the session's conversation, and moving it would split the session
// over two accounts and write its prompt's cache twice (T-335).
func TestGrowthSessionsCapLeavesASubagentWithItsLead(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	growthDefault(t)
	b := newResetBackend(t)
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthUsage(t, map[string]float64{"me@example.com": 10, "spare@example.com": 10}, nil)
	growthSessionsDefault(t, new(1))
	// the lead's conversation, named by its session as Claude Code names it
	lead := httptest.NewRecorder()
	lr := httptest.NewRequest("POST", CodexPath+"/responses", strings.NewReader(sessionsBody("one", false)))
	lr.Header.Set("Authorization", "Bearer chatgpt-token")
	lr.Header.Set("chatgpt-account-id", "acct-1")
	lr.Header.Set("x-claude-code-session-id", "s-1")
	New().Handler().ServeHTTP(lead, lr)
	if tried, _ := b.seen(); lead.Code != 200 || tried != "acct-1" {
		t.Fatalf("the lead's conversation: %d on %s", lead.Code, tried)
	}
	// a subagent's opening of its own, under the lead's session: acct-1 is
	// at its cap by the lead, and it stays there all the same
	b.mu.Lock()
	b.tried = nil
	b.mu.Unlock()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", CodexPath+"/responses", strings.NewReader(sessionsBody("sub", false)))
	req.Header.Set("Authorization", "Bearer chatgpt-token")
	req.Header.Set("chatgpt-account-id", "acct-1")
	req.Header.Set("x-claude-code-session-id", "s-1")
	req.Header.Set("x-claude-code-agent-id", "s-1-sub")
	New().Handler().ServeHTTP(rec, req)
	if code, body := rec.Code, rec.Body.String(); code != 200 || !strings.Contains(body, "pong") {
		t.Fatalf("the subagent: %d %s", code, body)
	}
	if tried, _ := b.seen(); tried != "acct-1" {
		t.Fatalf("the subagent went to %s, off its lead", tried)
	}
}

// The policy's cap and the hard cap hold together, each account at the
// least of them (T-356): a policy of 3 under a hard cap of 1 holds to 1,
// and a policy of 1 under a hard cap of 3 holds to 1 too. Without a policy
// the hard cap alone holds, as T-346 had it.
func TestGrowthSessionsCapIsTheLeastOfThePolicysAndTheHardOne(t *testing.T) {
	for _, c := range []struct {
		name         string
		policy, hard *int
		want         int
	}{
		{"policy under the hard cap", new(1), new(3), 1},
		{"hard cap under the policy", new(3), new(1), 1},
		{"policy alone", new(2), nil, 2},
		{"hard cap alone", nil, new(2), 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			codexSignedIn(t)
			growthDefault(t)
			provider.All()
			growthSessionsDefault(t, c.policy)
			hardSessions(t, c.hard)
			me := candidate{p: provider.Provider{ID: "codex", Account: &provider.Account{User: "me@example.com"}}, model: "gpt-5.5", rest: "codex@me@example.com"}
			if got := leastCap(provider.HardSessionsCap(), me); got != c.want {
				t.Fatalf("cap %d, want %d", got, c.want)
			}
		})
	}
}

// A lead's fresh opening counts while an old, ended stick of the same
// conversation is still in sticks.m (T-335 review).
func TestHeldLeadSeesAFreshOpeningBesideAnOldEndedStick(t *testing.T) {
	key := "t-review|lead"
	now := time.Now()
	sticks.Lock()
	sticks.m[key] = stick{at: now.Add(-2 * heldFor)}
	sticks.opening[key] = stick{at: now}
	sticks.Unlock()
	t.Cleanup(func() {
		sticks.Lock()
		delete(sticks.m, key)
		delete(sticks.opening, key)
		sticks.Unlock()
	})
	if !heldLeadOnLocked(key, now) {
		t.Fatal("a fresh opening beside an expired stick was not held")
	}
}
