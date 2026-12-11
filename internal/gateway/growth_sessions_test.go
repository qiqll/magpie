package gateway

// The growth policy's sessions cap (T-335): an account the policy holds
// to N conversations at once stops taking new ones while another account
// the request may reach is under its own cap, and takes them again once
// every account is at its cap (served as before, never refused). A
// conversation already answered keeps its account, a tool loop within a
// turn never moves, and with no cap set nothing changes.

import (
	"net/http/httptest"
	"strings"
	"testing"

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

// An account alone takes the conversations past the cap all the same:
// with nowhere else to start, the request is served there as before,
// never refused.
func TestGrowthSessionsCapWithNoOtherAccountServesIt(t *testing.T) {
	codexSignedIn(t)
	growthDefault(t)
	b := newResetBackend(t)
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthSessionsDefault(t, new(1))
	for _, said := range []string{"one", "two"} {
		if got := sessionsTried(t, b, sessionsBody(said, false)); got != "acct-1" {
			t.Fatalf("%s: tried %s, want acct-1", said, got)
		}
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
// sees the cap reached and starts on the other account. The account a
// conversation is counted on is where it was sent, and the count is
// taken and this one registered in one hold of the lock, so requests
// that come together don't all read the same empty count.
func TestGrowthSessionsAsideCountsAConversationStillOut(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	growthDefault(t)
	provider.All()
	growthSessionsDefault(t, new(1))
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
	// the first starts where routing put it, and is counted there while it
	// is out
	if _, _, moved := sessionsAside("t335|a", cs, planned{order: []Weighed{{}, {}}}, nil); moved != 0 {
		t.Fatalf("the first conversation moved by %d", moved)
	}
	// the second sees it there: acct-1 holds one, its cap
	got, _, moved := sessionsAside("t335|b", cs, planned{order: []Weighed{{}, {}}}, nil)
	if moved != 1 || got[0].who() != "codex@spare@example.com" {
		t.Fatalf("the second conversation: moved %d, first %s", moved, got[0].who())
	}
	if _, _, moved := sessionsAside("t335|c", cs, planned{order: []Weighed{{}, {}}}, nil); moved != 1 {
		t.Fatalf("the third conversation: moved %d", moved)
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
	if got := sessionsTried(t, b, sessionsBody("one", false)); got != "acct-1" {
		t.Fatalf("the lead's conversation: %s", got)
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

// A candidate routing put behind for its own reason isn't where a new
// conversation goes off an account at its cap (T-335): a provider's
// fallback while the provider's own model leads, an account used past
// lowShare, one all but spent. With none it may go to, the request is
// served where routing had it, as before.
func TestGrowthSessionsAsideLeavesTheAccountsRoutingHeldBack(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	growthDefault(t)
	provider.All()
	growthSessionsDefault(t, new(1))
	me := provider.Provider{ID: "codex", Account: &provider.Account{User: "me@example.com"}}
	spare := provider.Provider{ID: "codex", Account: &provider.Account{User: "spare@example.com"}}
	cs := []candidate{{p: me, model: "gpt-5.5", rest: "codex@me@example.com"}, {p: spare, model: "gpt-5.5", rest: "codex@spare@example.com"}}
	t.Cleanup(func() {
		sticks.Lock()
		for _, k := range []string{"t335|held", "t335|next", "t335|next2"} {
			delete(sticks.opening, k)
			delete(sticks.m, k)
		}
		sticks.Unlock()
	})
	// acct-1 holds one conversation, still out: at its cap of 1
	if _, _, moved := sessionsAside("t335|held", cs, planned{order: []Weighed{{}, {}}}, nil); moved != 0 {
		t.Fatalf("the held conversation moved by %d", moved)
	}
	for _, c := range []struct {
		name  string
		order Weighed
	}{
		{"a fallback while the provider's own leads", Weighed{Fallback: true}},
		{"used past lowShare", Weighed{Known: true, Used: 95}},
		{"all but spent", Weighed{Known: true, Used: 100}},
		{"resting", Weighed{Rest: &Rest{}}},
		{"held back for its provider's accounts at once", Weighed{Reserve: 1}},
	} {
		got, _, moved := sessionsAside("t335|next", cs, planned{order: []Weighed{{}, c.order}}, nil)
		if moved != 0 || got[0].who() != "codex@me@example.com" {
			t.Fatalf("%s: moved %d, first %s", c.name, moved, got[0].who())
		}
	}
	// and a candidate ready for a new one is where it goes
	got, _, moved := sessionsAside("t335|next2", cs, planned{order: []Weighed{{}, {}}}, nil)
	if moved != 1 || got[0].who() != "codex@spare@example.com" {
		t.Fatalf("a ready account: moved %d, first %s", moved, got[0].who())
	}
}
