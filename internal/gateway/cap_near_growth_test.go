package gateway

import (
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// codexAccountCandidate is Codex's candidate on the account user for
// model, as plan makes it.
func codexAccountCandidate(t *testing.T, user, model string) candidate {
	t.Helper()
	p, err := provider.Find("codex")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range p.AccountsOn() {
		if a.Account != nil && a.Account.User == user {
			return candidate{p: a.Provider, model: model, rest: a.ID}
		}
	}
	t.Fatalf("no Codex account %s", user)
	return candidate{}
}

// The growth policy's share holds a new account where a usage cap set on
// it would (the owner's decision of 2026-11-27, D4): near the share it is
// near its cap, so it takes one turn at a time (nearCap) as one near a
// usage cap does. The same account long past its ramp-up, at the same
// use, is near nothing.
func TestNearCapHoldsANewAccountAtItsGrowthShare(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	growthDefault(t)
	provider.All() // logins.json written with Codex's own account
	addedAgo(t, "codex", "me@example.com", 36*time.Hour)
	growthUsage(t, map[string]float64{"me@example.com": 49, "spare@example.com": 49}, map[string]float64{"me@example.com": 10, "spare@example.com": 10})
	c := codexAccountCandidate(t, "me@example.com", "gpt-5.5")
	if !provider.HoldCaps(c.p, "codex", "me@example.com").Holds() {
		t.Fatal("the growth policy holds nothing of a new account on its second day")
	}
	if used, near := nearCapOf(c, time.Now(), nearCapPoints); !near || used != 49 {
		t.Fatalf("a new account at 49%% of its five hours on its second day: near %v at %v; want near its growth share", near, used)
	}
	addedAgo(t, "codex", "me@example.com", 400*24*time.Hour)
	if _, near := nearCapOf(c, time.Now(), nearCapPoints); near {
		t.Fatal("an account past its ramp-up, no cap set on it, is near a cap at 49%")
	}
}
