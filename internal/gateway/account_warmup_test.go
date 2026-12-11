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
