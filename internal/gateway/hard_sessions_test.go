package gateway

// The hard sessions cap (settings.SessionsHard, T-346): at most N
// conversations of one subscription account run at once, whatever its
// growth policy. A conversation that would start on an account already at
// it starts on another account under its own cap when one is there, and is
// answered 429 when none is: never queued, never started on the account at
// its cap. One answered keeps its account, a turn under way and a subagent
// with its lead never move, and with no cap set nothing changes.

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// hardSessions makes the hard cap n (nil: none), as Settings › Growth
// policy saves it.
func hardSessions(t *testing.T, n *int) {
	t.Helper()
	s := settings.Load()
	s.SessionsHard = n
	if err := settings.Save(s); err != nil {
		t.Fatal(err)
	}
}

// An account its growth policy lets go is held to the hard cap all the
// same: its ramp-up skipped, provider.SessionsCap is 0, where the hard cap
// still refuses a second conversation with 429 (T-346 holds an account
// past its ramp-up, unlike a policy's Sessions, T-335).
func TestHardSessionsCapHoldsAnAccountThePolicyLetsGo(t *testing.T) {
	codexSignedIn(t)
	growthDefault(t)
	b := newResetBackend(t)
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthUsage(t, map[string]float64{"me@example.com": 10}, nil)
	// a policy holding each account to one conversation while it ramps,
	// whose ramp-up this account skips: the soft cap lets it go
	growthSessionsDefault(t, new(1))
	if err := provider.SkipGrowth("codex", "me@example.com"); err != nil {
		t.Fatal(err)
	}
	if n := (provider.Provider{ID: "codex", Account: &provider.Account{User: "me@example.com"}}).SessionsCap("me@example.com", time.Now()); n != 0 {
		t.Fatalf("the growth policy still holds the account to %d at once", n)
	}
	hardSessions(t, new(1))
	if got := sessionsTried(t, b, sessionsBody("one", false)); got != "acct-1" {
		t.Fatalf("the first conversation: %s", got)
	}
	// the second would start on the one account, already at its hard cap
	b.mu.Lock()
	b.tried = nil
	b.mu.Unlock()
	if code, body := sessionsPost(t, sessionsBody("two", false)); code != 429 {
		t.Fatalf("the second conversation: %d %s", code, body)
	}
	if tried, _ := b.seen(); tried != "" {
		t.Fatalf("the refused conversation was tried on %s", tried)
	}
}

// A new conversation starts on another account under its own cap while one
// is there, and is refused only once every account that serves the model is
// at it: never served on an account over its cap.
func TestHardSessionsCapStartsANewConversationElsewhere(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	b := newResetBackend(t)
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthUsage(t, map[string]float64{"me@example.com": 10, "spare@example.com": 10}, nil)
	hardSessions(t, new(1))
	for i, c := range []struct {
		said string
		want string
	}{
		{"one", "acct-1"},
		{"two", "acct-2"},
	} {
		if got := sessionsTried(t, b, sessionsBody(c.said, false)); got != c.want {
			t.Fatalf("conversation %d: tried %s, want %s", i+1, got, c.want)
		}
	}
	// both accounts hold one conversation: with no account under its cap,
	// the third is refused rather than started on either
	b.mu.Lock()
	b.tried = nil
	b.mu.Unlock()
	if code, body := sessionsPost(t, sessionsBody("three", false)); code != 429 {
		t.Fatalf("the third conversation: %d %s", code, body)
	}
	if tried, _ := b.seen(); tried != "" {
		t.Fatalf("the refused conversation was tried on %s", tried)
	}
}

// With no hard cap set every account takes them as before: four
// conversations all start on the first account (T-346 keeps the old
// behaviour unless a cap is set).
func TestHardSessionsCapOffChangesNothing(t *testing.T) {
	codexSignedIn(t)
	b := newResetBackend(t)
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthUsage(t, map[string]float64{"me@example.com": 10}, nil)
	hardSessions(t, nil)
	for _, said := range []string{"one", "two", "three", "four"} {
		if got := sessionsTried(t, b, sessionsBody(said, false)); got != "acct-1" {
			t.Fatalf("%s: tried %s, want acct-1", said, got)
		}
	}
}

// A turn under way keeps its account though it is at its cap: its vendor
// sealed the reasoning of the turn there, so a tool's answer goes on there,
// and only the conversation's next turn may be refused or start elsewhere.
func TestHardSessionsCapLeavesATurnUnderWay(t *testing.T) {
	codexSignedIn(t)
	b := newResetBackend(t)
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthUsage(t, map[string]float64{"me@example.com": 10}, nil)
	hardSessions(t, new(1))
	if got := sessionsTried(t, b, sessionsBody("one", false)); got != "acct-1" {
		t.Fatalf("the conversation: %s", got)
	}
	// its tool's answer goes on where the turn is, though the account is at
	// its cap of one
	if got := sessionsTried(t, b, sessionsBody("one", true)); got != "acct-1" {
		t.Fatalf("the tool answer: %s", got)
	}
}

// A request pinned to an account (X-Magpie-Account) that is at its cap is
// refused with 429, never sent to another account in its place; one pinned
// to an account under its cap is served there.
func TestHardSessionsCapHoldsAPinnedAccount(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	b := newResetBackend(t)
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthUsage(t, map[string]float64{"me@example.com": 10, "spare@example.com": 10}, nil)
	hardSessions(t, new(1))
	pinned := func(said, account string) (int, string) {
		t.Helper()
		b.mu.Lock()
		b.tried = nil
		b.mu.Unlock()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", CodexPath+"/responses", strings.NewReader(sessionsBody(said, false)))
		req.Header.Set("Authorization", "Bearer chatgpt-token")
		req.Header.Set("chatgpt-account-id", "acct-1")
		req.Header.Set(AccountHeader, account)
		New().Handler().ServeHTTP(rec, req)
		tried, _ := b.seen()
		return rec.Code, tried
	}
	if code, tried := pinned("one", "me@example.com"); code != 200 || tried != "acct-1" {
		t.Fatalf("the first conversation: %d on %q", code, tried)
	}
	if code, tried := pinned("two", "me@example.com"); code != 429 || tried != "" {
		t.Fatalf("the second, pinned to the account at its cap: %d on %q", code, tried)
	}
	if code, tried := pinned("three", "spare@example.com"); code != 200 || tried != "acct-2" {
		t.Fatalf("the third, pinned to the account under its cap: %d on %q", code, tried)
	}
}

// Conversations that start together don't all read one empty count: the
// count and this start's own registration are one hold of sticks, so with
// a cap of 1 only one of many at once is let through (T-346; #6958's rule).
func TestHardSessionsCapCountsAStartAtOnce(t *testing.T) {
	fresh(t)
	me := provider.Provider{ID: "codex", Account: &provider.Account{User: "me@example.com"}}
	cs := []candidate{{p: me, model: "gpt-5.5", rest: "codex@me@example.com"}}
	const most = 1
	keys := make([]string, 24)
	t.Cleanup(func() {
		sticks.Lock()
		for _, k := range keys {
			delete(sticks.opening, k)
			delete(sticks.m, k)
		}
		sticks.Unlock()
	})
	var started atomic.Int32
	var wg sync.WaitGroup
	for i := range keys {
		keys[i] = fmt.Sprintf("t346|start-%d", i)
		wg.Add(1)
		go func(k string) {
			defer wg.Done()
			if out, _ := hardCapLeft(k, cs, planned{order: []Weighed{{}}}, most); len(out) > 0 {
				started.Add(1)
			}
		}(keys[i])
	}
	wg.Wait()
	if got := started.Load(); got != most {
		t.Fatalf("%d conversations started under a cap of %d", got, most)
	}
}

// Stays: Strict and Stays: Turn are held to the hard cap too: a new
// conversation goes through routing as any other (strict keeps a
// conversation that has an account, and a turn under way is not afresh),
// so a second one is refused while the account is at its cap.
func TestHardSessionsCapHoldsStrictAndTurn(t *testing.T) {
	for _, mode := range []string{provider.AffinityStrict, provider.AffinityTurn} {
		t.Run(mode, func(t *testing.T) {
			codexSignedIn(t)
			b := newResetBackend(t)
			if err := provider.SetRouting("codex", provider.Ordered); err != nil {
				t.Fatal(err)
			}
			if err := provider.SetAffinity("codex", mode); err != nil {
				t.Fatal(err)
			}
			provider.All()
			growthUsage(t, map[string]float64{"me@example.com": 10}, nil)
			hardSessions(t, new(1))
			if got := sessionsTried(t, b, sessionsBody("one", false)); got != "acct-1" {
				t.Fatalf("the first conversation: %s", got)
			}
			b.mu.Lock()
			b.tried = nil
			b.mu.Unlock()
			if code, body := sessionsPost(t, sessionsBody("two", false)); code != 429 {
				t.Fatalf("the second conversation: %d %s", code, body)
			}
		})
	}
}

// A request that names a subagent but no lead the gateway holds is counted
// as a conversation of its own: a made-up agent id can't step past the cap.
func TestHardSessionsCapCountsASubagentWithNoLead(t *testing.T) {
	codexSignedIn(t)
	b := newResetBackend(t)
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthUsage(t, map[string]float64{"me@example.com": 10}, nil)
	hardSessions(t, new(1))
	if got := sessionsTried(t, b, sessionsBody("one", false)); got != "acct-1" {
		t.Fatalf("the lead's conversation: %s", got)
	}
	// an agent id with no conversation of its own behind it, the account at
	// its cap: refused as a new conversation, not waved through
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", CodexPath+"/responses", strings.NewReader(sessionsBody("made-up", false)))
	req.Header.Set("Authorization", "Bearer chatgpt-token")
	req.Header.Set("chatgpt-account-id", "acct-1")
	req.Header.Set("x-claude-code-session-id", "no-such-session")
	req.Header.Set("x-claude-code-agent-id", "no-such-session-sub")
	New().Handler().ServeHTTP(rec, req)
	if code := rec.Code; code != 429 {
		t.Fatalf("a subagent with no lead: %d %s", code, rec.Body.String())
	}
}

// A subagent's first request goes with its lead, never refused or moved for
// the cap: it is part of the session's conversation, and moving it would
// split the session over two accounts (T-335, T-346).
func TestHardSessionsCapLeavesASubagentWithItsLead(t *testing.T) {
	codexSignedIn(t)
	b := newResetBackend(t)
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthUsage(t, map[string]float64{"me@example.com": 10}, nil)
	hardSessions(t, new(1))
	// the lead's conversation, under the session its subagent names
	lead := httptest.NewRequest("POST", CodexPath+"/responses", strings.NewReader(sessionsBody("one", false)))
	lead.Header.Set("Authorization", "Bearer chatgpt-token")
	lead.Header.Set("chatgpt-account-id", "acct-1")
	lead.Header.Set("x-claude-code-session-id", "s-1")
	rec := httptest.NewRecorder()
	New().Handler().ServeHTTP(rec, lead)
	if code, body := rec.Code, rec.Body.String(); code != 200 || !strings.Contains(body, "pong") {
		t.Fatalf("the lead's conversation: %d %s", code, body)
	}
	b.mu.Lock()
	b.tried = nil
	b.mu.Unlock()
	rec = httptest.NewRecorder()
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
