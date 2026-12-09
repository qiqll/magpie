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
func TestSessionsCapStartsANewConversationElsewhere(t *testing.T) {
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
func TestSessionsCapWithNoOtherAccountServesIt(t *testing.T) {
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
func TestSessionsCapLeavesATurnUnderWay(t *testing.T) {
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
