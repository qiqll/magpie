package gateway

// The hard sessions cap (settings.SessionsHard, T-346): at most N
// conversations of one subscription account run at once, whatever its
// growth policy. A conversation that would start on an account already at
// it starts on another account under its own cap when one is there, and is
// answered 429 when none is: never queued, never started on the account at
// its cap. One answered keeps its account, a turn under way and a subagent
// with its lead never move, and with no cap set nothing changes. Nor does a
// fallback after the plan bring an account at its cap back into it: not the
// unlisted ones, the one autoReset spends a reset of, nor a bound user's
// spare (T-349).

import (
	"fmt"
	"net/http/httptest"
	"slices"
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
			if out, _, _ := hardCapLeft(k, cs, planned{order: []Weighed{{}}}, most); len(out) > 0 {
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

func TestHardSessionsCapMovesOpeningToFallbackAccount(t *testing.T) {
	fresh(t)
	hard := 1
	a := candidate{p: provider.Provider{ID: "codex", Account: &provider.Account{User: "a@example.com"}}, model: "gpt-5.5", rest: "codex@a@example.com"}
	b := candidate{p: provider.Provider{ID: "codex", Account: &provider.Account{User: "b@example.com"}}, model: "gpt-5.5", rest: "codex@b@example.com"}
	key := "h3|fallback"
	if out, _, _ := hardCapLeft(key, []candidate{a}, planned{order: []Weighed{{}}}, hard); len(out) != 1 {
		t.Fatal("initial account was not admitted")
	}
	caps := convCaps{hard: hard, caps: map[string]int{a.who(): hard, b.who(): hard}, held: map[string]int{}}
	if !migrateOpening(key, b, caps) {
		t.Fatal("fallback account should have room")
	}
	sticks.Lock()
	got := sticks.opening[key]
	delete(sticks.opening, key)
	sticks.Unlock()
	if got.who != b.who() {
		t.Fatalf("opening held on %q, want fallback %q", got.who, b.who())
	}
	sticks.Lock()
	sticks.m["h3|other"] = stick{who: b.who(), at: time.Now()}
	sticks.opening[key] = stick{who: a.who(), at: time.Now()}
	sticks.Unlock()
	if migrateOpening(key, b, convCaps{hard: hard, caps: map[string]int{b.who(): hard}, held: map[string]int{b.who(): hard}}) {
		t.Fatal("full fallback account admitted")
	}
	sticks.Lock()
	delete(sticks.opening, key)
	delete(sticks.m, "h3|other")
	sticks.Unlock()
}

func TestHardSessionsCapCountsAnIsolatedSubagent(t *testing.T) {
	fresh(t)
	me := provider.Provider{ID: "codex", Account: &provider.Account{User: "me@example.com"}}
	sticks.Lock()
	sticks.m["h5|missing|agent:child"] = stick{who: "codex@me@example.com", at: time.Now()}
	sticks.Unlock()
	t.Cleanup(func() {
		sticks.Lock()
		delete(sticks.m, "h5|missing|agent:child")
		sticks.Unlock()
	})
	cs := []candidate{{p: me, model: "gpt-5.5", rest: "codex@me@example.com"}}
	if out, _, _ := hardCapLeft("h5|next", cs, planned{order: []Weighed{{}}}, 1); len(out) != 0 {
		t.Fatalf("new conversation admitted alongside an isolated subagent: %+v", out)
	}
}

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

// The account a model's refusal brings back (unlistedNext, whose own list
// was fetched before it was given the model) is held to the hard cap too:
// one already running its cap of conversations isn't asked for this new
// one, though it is the only account that could serve it (T-349).
func TestHardSessionsCapHoldsAnUnlistedAccountBroughtBack(t *testing.T) {
	t.Cleanup(provider.AntigravityBuiltinForTest()) // the retired built-in route
	s, _, asked := unlistedArgon(t, map[string]string{
		"a@example.com": `{"models":{"gemini-3.8-flash":{},"gemini-4-argon":{"displayName":"Gemini 4 Argon"}}}`,
		"b@example.com": `{"models":{"gemini-3.8-flash":{}}}`,
	}, func() (int, string) { return 404, codeAssistNotFound })
	hardSessions(t, new(1))
	post := func(said, model, account string) (int, string) {
		t.Helper()
		body := `{"model":"` + model + `","stream":false,"messages":[{"role":"user","content":"` + said + `"}]}`
		rec := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
		if account != "" {
			r.Header.Set(AccountHeader, account)
		}
		s.Handler().ServeHTTP(rec, r)
		return rec.Code, rec.Body.String()
	}
	// b, whose own list lacks Gemini 4, holds a conversation of its own
	if code, out := post("one", "antigravity/gemini-3.8-flash", "b@example.com"); code != 200 || !strings.Contains(out, "from b@example.com") {
		t.Fatalf("b's own conversation: %d %s", code, out)
	}
	asked()
	// a refuses Gemini 4 as one it isn't given: b is the account that
	// refusal brings back, and it is at its cap. The conversation is
	// refused with a's own answer, never served on b
	if code, out := post("two", "antigravity/gemini-4-argon", ""); code != 404 || !strings.Contains(out, "Requested entity was not found") {
		t.Fatalf("the second conversation: %d %s, want a's refusal", code, out)
	}
	if got := asked(); len(got) != 1 || got[0] != "a@example.com" {
		t.Errorf("asked %v, want a alone", got)
	}
}

// The account autoReset brings back once everyone is out of their
// allowance is held to the hard cap too: one already running its cap of
// conversations doesn't spend a reset for this new one, and the request is
// refused with 429 as any other under the cap (T-349).
func TestHardSessionsCapHoldsAnAccountAutoResetBringsBack(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	b := newResetBackend(t, "acct-1", "acct-2")
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthUsage(t, map[string]float64{"me@example.com": 20, "spare@example.com": 20}, nil)
	b.mu.Lock()
	b.out["acct-1"] = false // me answers the first conversation
	b.mu.Unlock()
	hardSessions(t, new(1))
	if got := sessionsTried(t, b, sessionsBody("one", false)); got != "acct-1" {
		t.Fatalf("the first conversation: %s", got)
	}
	// me is at its week's end and set not to spend its credits, held: only
	// a reset of its own would bring it back. spare has room on paper, its
	// vendor refuses the turn as out of its allowance
	capUsage(t, map[string]float64{"me@example.com": 100, "spare@example.com": 20})
	if err := provider.SetCodexCredits("me@example.com", false); err != nil {
		t.Fatal(err)
	}
	if err := provider.SetCodexAutoReset("me@example.com", true); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.tried = nil
	b.mu.Unlock()
	code, out := sessionsPost(t, sessionsBody("two", false))
	if code != 429 {
		t.Fatalf("the second conversation: %d %s", code, out)
	}
	if tried, spent := b.seen(); tried != "acct-2" || spent != "" {
		t.Fatalf("tried %q, spent a reset of %q", tried, spent)
	}
}

// A spare added for a bound user (growUser), once the user's own account
// is out of its allowance, is held to the hard cap too: one already
// running its cap of conversations isn't added for this new one, nor is
// the user bound to it, and the user is told its own account's limit
// (T-349).
func TestHardSessionsCapHoldsAUsersSpare(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	out, asked := limitUpstream(t)
	// dave is on me (acct-1), bob on spare (acct-2)
	writeUsers(t, userFile{Users: map[string]map[string]userBinding{"codex": {
		"dave": {Who: "codex@me@example.com", Account: "me@example.com"},
		"bob":  {Who: "codex@spare@example.com", Account: "spare@example.com"},
	}}})
	s := byUserUpTo(t, New(), 2) // room for a spare
	hardSessions(t, new(1))
	if rec := userPost(s, "codex/gpt-5.5", "dave", "dave's"); rec.Code != 200 {
		t.Fatalf("dave's conversation: %d %s", rec.Code, rec.Body.String())
	}
	if got := asked(true); len(got) != 1 || got[0] != "acct-1" {
		t.Fatalf("dave's conversation asked %v", got)
	}
	// bob's account is out for hours: the spare growUser would add is me,
	// at its cap of one with dave's conversation
	out("acct-2", 7200)
	rec := userPost(s, "codex/gpt-5.5", "bob", "bob's")
	if got := asked(true); slices.Contains(got, "acct-1") {
		t.Fatalf("bob's new conversation went to the account at its cap: %d asked %v: %s", rec.Code, got, rec.Body.String())
	}
	if rec.Code != 429 {
		t.Fatalf("bob's new conversation: %d %s", rec.Code, rec.Body.String())
	}
	if got := seatsIn(t, "codex")["bob"]; len(got) != 1 || got[0] != "spare@example.com" {
		t.Fatalf("bob bound to %v", got)
	}
}
