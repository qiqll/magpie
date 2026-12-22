package gateway

// The binding policy by an account's plan type (T-362, 需求方
// 2026-12-15): --bind=user binds a user to an account by how many users
// the account's tier shares it with (T-243, ProviderShares). A provider
// may set that share by the account's plan too (settings.ProviderPlanShares):
// a Pro account and a Free one of the same provider then take different
// numbers of users of one tier, each on its own. An account's plan is the
// one the user set for it (provider.AccountPlans) or its agent's
// (Account.Plan); a plan with no shares of its own follows the provider's
// shares by tier, so a provider that sets none binds every account as
// before. The user may also let users of different tiers share one
// account (settings.ProviderSharesMixTiers, by provider), which is off by
// default: as before, an account is shared by users of one tier only.

import (
	"slices"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// bindShares is how binding takes a provider's accounts: the tiers with
// the provider's shares by tier for every account (base), by account plan
// for the plans it sets shares of its own for (byPlan), each account's
// plan (plan), and whether users of different tiers share one account
// (mix). The zero shares carries no plan and mixes nothing.
type bindShares struct {
	base   Tiers
	byPlan map[string]Tiers  // plan key (settings.PlanKey) → tiers with its shares
	plan   map[string]string // account who, lower-cased → its plan key, "" unknown
	mix    bool
}

// tiersOf is the shares an account who follows: its plan's, or the
// provider's by tier when its plan sets none (or it has no plan).
func (b bindShares) tiersOf(who string) Tiers {
	if key := b.plan[strings.ToLower(who)]; key != "" {
		if t, ok := b.byPlan[key]; ok {
			return t
		}
	}
	return b.base
}

// tierFor is t, a user's tier, as it holds for account who: its share the
// account's plan's, or the provider's by tier.
func (b bindShares) tierFor(who string, t Tier) Tier {
	if x, ok := b.tiersOf(who).find(t.Name); ok {
		t.Share = x.Share
	}
	return t
}

// bindSharesFor is how binding takes p's accounts as Settings says: tiers
// are the provider's shares by tier already applied (tiersFor), with its
// shares by account plan on top, and each of p's accounts' plan read. It
// reads settings.json and providers.json: never with userBinds held. An
// error is settings.json unreadable and never read in this process, which
// binding takes as unknown.
func bindSharesFor(p provider.Provider, tiers Tiers) (bindShares, error) {
	plans, mix, err := allPlanShares()
	if err != nil {
		return bindShares{}, err
	}
	bs := bindShares{base: tiers, mix: mix.For(p.ID)}
	own := plans[p.ID]
	if len(own) == 0 {
		// no plan has shares of its own: every account follows the
		// provider's by tier, and its plan needn't be read (T-362)
		return bs, nil
	}
	bs.plan = map[string]string{}
	for key, byTier := range own {
		// a plan as it is looked up: one written by hand in another
		// spelling ("Pro") is the same plan, and one that can't be a plan
		// type is none
		key = settings.PlanKey(key)
		if key == "" || settings.CheckPlan(key) != "" || len(byTier) == 0 {
			continue
		}
		t := tiers.forProvider(byTier)
		if was, twice := bs.byPlan[key]; twice {
			t = stricter(was, t)
		}
		if bs.byPlan == nil {
			bs.byPlan = map[string]Tiers{}
		}
		bs.byPlan[key] = t
	}
	for _, c := range seatCandidates(p) {
		if a := c.p.Account; a != nil {
			plan := c.p.PlanOf(a)
			if settings.CheckPlan(plan) != "" {
				plan = "" // not a plan type magpie knows: the provider's
			}
			bs.plan[strings.ToLower(c.who())] = settings.PlanKey(plan)
		}
	}
	return bs, nil
}

// stricter is two shares of one plan, named twice in settings.json (by
// hand, in two spellings), as one: each tier the fewer users, 0 (any
// number) the most.
func stricter(a, b Tiers) Tiers {
	out := a
	out.Tiers = slices.Clone(a.Tiers)
	for _, y := range b.Tiers {
		i := slices.IndexFunc(out.Tiers, func(x Tier) bool { return x.Name == y.Name })
		if i < 0 {
			out.Tiers = append(out.Tiers, y)
			continue
		}
		if was := out.Tiers[i].Share; y.Share == 0 || was != 0 && y.Share < was {
			out.Tiers[i].Share = y.Share
		}
	}
	return out
}

// PlanShares is every provider's shares by its accounts' plan type
// (settings.ProviderPlanShares), for the Users page to say what an
// account of each plan takes (T-364): provider → plan → tier → share.
// nil for none, and an error when settings.json can't be read.
func PlanShares() (map[string]map[string]map[string]int, error) {
	plans, _, err := allPlanShares()
	return plans, err
}

// allPlanShares is every provider's shares by account plan
// (settings.ProviderPlanShares) and which providers let users of different
// tiers share an account (settings.ProviderSharesMixTiers), as settings.json
// last read whole. A settings.json that doesn't read is unknown, never
// "none": the values read before in this process still hold, and with
// none read before it is the error. A test's to set.
var allPlanShares = func() (map[string]map[string]map[string]int, settings.MixTiers, error) {
	s, err := settings.SharedChecked()
	return planSharesFrom(s, err)
}

// planSharesFrom is allPlanShares of settings read as s, or err.
func planSharesFrom(s settings.Settings, err error) (map[string]map[string]map[string]int, settings.MixTiers, error) {
	planSharesRead.Lock()
	defer planSharesRead.Unlock()
	if err != nil {
		if !planSharesRead.ok {
			return nil, nil, err
		}
		return planSharesRead.m, planSharesRead.mix, nil
	}
	planSharesRead.m, planSharesRead.mix, planSharesRead.ok = s.ProviderPlanShares, s.ProviderSharesMixTiers, true
	return s.ProviderPlanShares, s.ProviderSharesMixTiers, nil
}

// planSharesRead is settings.ProviderPlanShares and ProviderSharesMixTiers
// as last read whole.
var planSharesRead struct {
	sync.Mutex
	m   map[string]map[string]map[string]int
	mix settings.MixTiers
	ok  bool
}
