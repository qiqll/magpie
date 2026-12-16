package gateway

// A new subscription account warming up (settings.NewAccountWarmupHours,
// T-354) isn't given a conversation that reaches magpie with a long
// history already, while a warmed account can take it: its first requests
// being conversations hundreds of messages long is what an account passed
// between people looks like (需求方 2026-12-11). A short conversation
// still starts there, and with no warm-up set, or every account warming,
// routing's order stands.

import (
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// accountWarmup makes the warm-up hours (nil: none), as Settings › Growth
// policy saves it.
func accountWarmup(t *testing.T, hours *int) {
	t.Helper()
	s := settings.Load()
	s.NewAccountWarmupHours = hours
	if err := settings.Save(s); err != nil {
		t.Fatal(err)
	}
}

// usedAgo has the account user of id added and first served ago before
// now in providers.json, as an account in use that long would be.
func usedAgo(t *testing.T, id, user string, ago time.Duration) {
	t.Helper()
	ps, err := provider.Stored()
	if err != nil {
		t.Fatal(err)
	}
	for i := range ps {
		if ps[i].ID != id {
			continue
		}
		at := time.Now().Add(-ago).UTC().Truncate(time.Second)
		if ps[i].AccountAdded == nil {
			ps[i].AccountAdded = map[string]time.Time{}
		}
		if ps[i].AccountFirstUsed == nil {
			ps[i].AccountFirstUsed = map[string]time.Time{}
		}
		ps[i].AccountAdded[user], ps[i].AccountFirstUsed[user] = at, at
		if _, _, err := provider.Restore(ps[i : i+1]); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatalf("no %s in providers.json", id)
}

// warmupLongBody is a conversation's request past warmupLong tokens, as one
// carried on from another account reaches magpie.
func warmupLongBody(said string) string {
	return sessionsBody(said+" "+strings.Repeat("history ", warmupLong*4/8+1000), false)
}

func TestNewAccountWarmupKeepsALongConversationOff(t *testing.T) {
	for _, c := range []struct {
		name  string
		hours *int
		spare time.Duration // how long ago the spare was first used; 0 warming too
		body  string
		want  string
	}{
		{"long, a warmed account there", new(24), 10 * 24 * time.Hour, warmupLongBody("long"), "acct-2"},
		{"short, a warmed account there", new(24), 10 * 24 * time.Hour, sessionsBody("short", false), "acct-1"},
		{"long, no warm-up set", nil, 10 * 24 * time.Hour, warmupLongBody("off"), "acct-1"},
		{"long, every account warming", new(24), time.Hour, warmupLongBody("all"), "acct-1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			codexSignedIn(t, "spare@example.com")
			b := newResetBackend(t)
			if err := provider.SetRouting("codex", provider.Ordered); err != nil {
				t.Fatal(err)
			}
			provider.All() // Codex's own account added now: warming
			growthUsage(t, map[string]float64{"me@example.com": 10, "spare@example.com": 10}, nil)
			usedAgo(t, "codex", "spare@example.com", c.spare)
			accountWarmup(t, c.hours)
			if got := sessionsTried(t, b, c.body); got != c.want {
				t.Fatalf("tried %s, want %s", got, c.want)
			}
		})
	}
}

// The warm-up ends with its hours: the first account, first served an hour
// before its 24 hours are up, is passed over for a long conversation, and
// an hour after them it takes one, as any warmed account would.
func TestNewAccountWarmupEndsWithItsHours(t *testing.T) {
	for _, c := range []struct {
		name string
		used time.Duration // how long ago the first account was first used
		want string
	}{
		{"an hour before it ends", 23 * time.Hour, "acct-2"},
		{"an hour after it ended", 25 * time.Hour, "acct-1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			codexSignedIn(t, "spare@example.com")
			b := newResetBackend(t)
			if err := provider.SetRouting("codex", provider.Ordered); err != nil {
				t.Fatal(err)
			}
			provider.All()
			growthUsage(t, map[string]float64{"me@example.com": 10, "spare@example.com": 10}, nil)
			usedAgo(t, "codex", "me@example.com", c.used)
			usedAgo(t, "codex", "spare@example.com", 10*24*time.Hour)
			accountWarmup(t, new(24))
			if got := sessionsTried(t, b, warmupLongBody("ends")); got != c.want {
				t.Fatalf("tried %s, want %s", got, c.want)
			}
		})
	}
}

// warmupGrowBody is the conversation said began with first, its reply,
// then a long turn: the same conversation as sessionsBody(first), grown
// past warmupLong.
func warmupGrowBody(first string) string {
	items := []string{
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"` + first + `"}]}`,
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"pong"}]}`,
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"` + strings.Repeat("history ", warmupLong*4/8+1000) + `"}]}`,
	}
	return `{"model":"gpt-5.5","stream":true,"input":[` + strings.Join(items, ",") + `]}`
}

// Every Stays is held (T-354 review H1): a long conversation's next turn
// under Stays: Turn, routed as a new turn rather than afresh, doesn't go
// to the account still warming either, nor under Stays: Off. Red at
// 0c2e28577 for Turn and Off, where only an afresh conversation was held.
func TestNewAccountWarmupHoldsEveryStays(t *testing.T) {
	for _, mode := range []string{"", provider.AffinitySession, provider.AffinityStrict, provider.AffinityTurn, provider.AffinityOff} {
		t.Run("stays "+mode, func(t *testing.T) {
			codexSignedIn(t, "spare@example.com")
			b := newResetBackend(t)
			if err := provider.SetRouting("codex", provider.Ordered); err != nil {
				t.Fatal(err)
			}
			if err := provider.SetAffinity("codex", mode); err != nil {
				t.Fatal(err)
			}
			provider.All()
			growthUsage(t, map[string]float64{"me@example.com": 10, "spare@example.com": 10}, nil)
			usedAgo(t, "codex", "spare@example.com", 10*24*time.Hour)
			accountWarmup(t, new(24))
			body := warmupLongBody("every-" + mode)
			for turn := 1; turn <= 2; turn++ {
				if got := sessionsTried(t, b, body); got != "acct-2" {
					t.Fatalf("turn %d: tried %s, want acct-2", turn, got)
				}
			}
		})
	}
}

// A conversation that began on the account still warming, short, and grew
// past warmupLong there stays on it (T-354 review H2): the warm-up holds
// conversations carried in long, never one the account grew itself. Red
// at 0c2e28577, where its cache gone cold moved it to the warmed account.
func TestNewAccountWarmupKeepsAConversationThatGrewThere(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	b := newResetBackend(t)
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthUsage(t, map[string]float64{"me@example.com": 10, "spare@example.com": 10}, nil)
	usedAgo(t, "codex", "spare@example.com", 10*24*time.Hour)
	accountWarmup(t, new(24))
	if got := sessionsTried(t, b, sessionsBody("grew", false)); got != "acct-1" {
		t.Fatalf("the short start: tried %s, want acct-1", got)
	}
	if got := sessionsTried(t, b, warmupGrowBody("grew")); got != "acct-1" {
		t.Fatalf("grown long: tried %s, want acct-1, where it grew", got)
	}
}

// The caps of conversations at once drop an account at its cap and keep
// the order of the rest (T-354 review M1, T-356): the warmed account
// warmupAside put ahead of one still warming stays ahead once the first is
// dropped, so no cap moves a long conversation back onto the warming one.
func TestNewAccountWarmupCapsKeepTheWarmedAhead(t *testing.T) {
	codexSignedIn(t, "spare@example.com", "third@example.com")
	growthDefault(t)
	provider.All()
	growthSessionsDefault(t, new(1))
	// all three ramping up, held by the policy
	usedAgo(t, "codex", "spare@example.com", 24*time.Hour)
	usedAgo(t, "codex", "third@example.com", 24*time.Hour)
	acct := func(u string) candidate {
		return candidate{p: provider.Provider{ID: "codex", Account: &provider.Account{User: u}}, model: "gpt-5.5", rest: "codex@" + u}
	}
	// warmed ones first, the one still warming last, as warmupAside leaves them
	cs := []candidate{acct("spare@example.com"), acct("third@example.com"), acct("me@example.com")}
	t.Cleanup(func() {
		sticks.Lock()
		for _, k := range []string{"t354|held", "t354|long"} {
			delete(sticks.opening, k)
			delete(sticks.m, k)
		}
		sticks.Unlock()
	})
	// the first warmed one holds a conversation, at its cap of 1
	hardCapLeft("t354|held", cs, planned{order: []Weighed{{}, {}, {}}}, 0)
	got, _, _ := hardCapLeft("t354|long", cs, planned{order: []Weighed{{}, {}, {}}}, 0)
	if len(got) != 2 || got[0].who() != "codex@third@example.com" || got[1].who() != "codex@me@example.com" {
		t.Fatalf("left %v, want the other warmed one first, then the one warming", got)
	}
}

// A long conversation doesn't fall to the account still warming when the
// warmed one that may take it is at its cap (T-354 review H1, after
// T-356): with a warmed account at its policy's cap and only a warming one
// left, the request is refused with 429 and tried on nobody, rather than
// make a new account's first request the very conversation it is there to
// keep off it.
func TestNewAccountWarmupRefusesWhenOnlyWarmingAccountsAreLeft(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	b := newResetBackend(t)
	if err := provider.SetRouting("codex", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	provider.All()
	growthUsage(t, map[string]float64{"me@example.com": 10, "spare@example.com": 10}, nil)
	growthSessionsDefault(t, new(1))
	usedAgo(t, "codex", "me@example.com", 10*24*time.Hour)
	usedAgo(t, "codex", "spare@example.com", time.Minute) // added a minute ago: warming
	accountWarmup(t, new(24))
	// me (warmed) holds one conversation, at its cap of 1
	if got := sessionsTried(t, b, sessionsBody("held", false)); got != "acct-1" {
		t.Fatalf("the first conversation: %s", got)
	}
	b.mu.Lock()
	b.tried = nil
	b.mu.Unlock()
	code, body := sessionsPost(t, warmupLongBody("long-foreign"))
	if code != 429 || !strings.Contains(body, "still warming up") {
		t.Fatalf("a long one with only the warming account left: %d %s", code, body)
	}
	if tried, _ := b.seen(); tried != "" {
		t.Fatalf("the refused conversation was tried on %s", tried)
	}
}
