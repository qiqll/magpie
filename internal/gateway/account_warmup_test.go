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

// The soft sessions cap (T-335) doesn't move a long conversation onto the
// account still warming when the warmed one is at its cap (T-354 review
// M1): sessionsAside passes the warming ones over, and the order stands.
func TestNewAccountWarmupSessionsCapLeavesTheWarmingAccount(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	growthDefault(t)
	provider.All()
	growthSessionsDefault(t, new(1))
	// the spare ramping up, so its growth policy holds it to one at once
	usedAgo(t, "codex", "spare@example.com", 24*time.Hour)
	if n := (provider.Provider{ID: "codex", Account: &provider.Account{User: "spare@example.com"}}).SessionsCap("spare@example.com", time.Now()); n != 1 {
		t.Fatalf("the spare is held to %d at once, want 1", n)
	}
	me := provider.Provider{ID: "codex", Account: &provider.Account{User: "me@example.com"}}
	spare := provider.Provider{ID: "codex", Account: &provider.Account{User: "spare@example.com"}}
	// spare first, holding one conversation at its cap of 1
	cs := []candidate{{p: spare, model: "gpt-5.5", rest: "codex@spare@example.com"}, {p: me, model: "gpt-5.5", rest: "codex@me@example.com"}}
	t.Cleanup(func() {
		sticks.Lock()
		for _, k := range []string{"t354|held", "t354|long", "t354|short"} {
			delete(sticks.opening, k)
			delete(sticks.m, k)
		}
		sticks.Unlock()
	})
	if _, _, moved := sessionsAside("t354|held", cs, planned{order: []Weighed{{}, {}}}, nil); moved != 0 {
		t.Fatalf("the held conversation moved by %d", moved)
	}
	if got, _, moved := sessionsAside("t354|long", cs, planned{order: []Weighed{{}, {}}}, []bool{false, true}); moved != 0 || got[0].who() != "codex@spare@example.com" {
		t.Fatalf("a long one: moved %d onto %s", moved, got[0].who())
	}
	// a short one (no warming told) goes to the warming account as before
	if got, _, moved := sessionsAside("t354|short", cs, planned{order: []Weighed{{}, {}}}, nil); moved != 1 || got[0].who() != "codex@me@example.com" {
		t.Fatalf("a short one: moved %d, first %s", moved, got[0].who())
	}
}
