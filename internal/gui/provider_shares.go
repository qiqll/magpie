package gui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// shareTierJSON is a tier of user-tiers.json as Settings › Growth
// policy's shares by provider name it (T-243): its name, its aliases and
// its share in the file.
type shareTierJSON struct {
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"`
	Share   int      `json:"share"`
}

// shareProviderJSON is a provider a share can be set for.
type shareProviderJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// shareTiers is user-tiers.json's tiers as the gateway reads them, in
// their order, none while it can't be read.
func shareTiers() []shareTierJSON {
	t, err := gateway.UserTiers()
	if err != nil {
		return []shareTierJSON{}
	}
	out := make([]shareTierJSON, 0, len(t.Tiers))
	for _, x := range t.Tiers {
		var as []string
		for a, n := range t.Aliases {
			if n == x.Name {
				as = append(as, a)
			}
		}
		slices.Sort(as)
		out = append(out, shareTierJSON{Name: x.Name, Aliases: as, Share: x.Share})
	}
	return out
}

// shareProviders is every provider in Providers, by id.
func shareProviders() []shareProviderJSON {
	out := []shareProviderJSON{}
	for _, p := range provider.All() {
		out = append(out, shareProviderJSON{ID: p.ID, Name: p.Name})
	}
	return out
}

// providerShares is in, the shares by tier the user set for provider
// pid, as Settings keeps them: each tier by its name in user-tiers.json
// (one of its aliases or another case taken), 0 to settings.ShareMost
// users; or why it can't be taken. A provider not in Providers takes
// none but an empty set, which clears it.
func providerShares(pid string, in map[string]int) (map[string]int, error) {
	if strings.TrimSpace(pid) == "" {
		return nil, fmt.Errorf("no provider named")
	}
	if len(in) == 0 {
		return nil, nil
	}
	if !providerInList(pid) {
		return nil, fmt.Errorf("%q isn't in Providers", pid)
	}
	return tierShares(in)
}

// providerPlanShares is in, the shares by tier the user set for accounts
// of provider pid's plan (T-362): the plan cleaned and kept by
// settings.PlanKey, its shares as providerShares'; nil clears that plan's
// policy.
func providerPlanShares(pid, plan string, in map[string]int) (string, map[string]int, error) {
	if strings.TrimSpace(pid) == "" {
		return "", nil, fmt.Errorf("no provider named")
	}
	if bad := settings.CheckPlan(plan); bad != "" {
		return "", nil, fmt.Errorf("%s", bad)
	}
	key := settings.PlanKey(plan)
	if len(in) == 0 {
		return key, nil, nil
	}
	if !providerInList(pid) {
		return "", nil, fmt.Errorf("%q isn't in Providers", pid)
	}
	shares, err := tierShares(in)
	return key, shares, err
}

// providerInList says pid is one of Providers.
func providerInList(pid string) bool {
	return slices.ContainsFunc(provider.All(), func(p provider.Provider) bool { return p.ID == pid })
}

// tierShares is in, each tier by its name in user-tiers.json (one of its
// aliases or another case taken), 0 to settings.ShareMost users; or why
// it can't be taken.
func tierShares(in map[string]int) (map[string]int, error) {
	t, err := gateway.UserTiers()
	if err != nil {
		return nil, fmt.Errorf("the tiers aren't known, as user-tiers.json doesn't read: %v", err)
	}
	out := map[string]int{}
	for name, n := range in {
		x, ok := t.Named(name)
		if !ok {
			return nil, fmt.Errorf("%q is none of user-tiers.json's tiers", name)
		}
		if _, twice := out[x.Name]; twice {
			return nil, fmt.Errorf("tier %s is named twice", x.Name)
		}
		if n < 0 || n > settings.ShareMost {
			return nil, fmt.Errorf("tier %s: an account is shared by 1 to %d users, or 0 for any number, not %d", x.Name, settings.ShareMost, n)
		}
		out[x.Name] = n
	}
	return out, nil
}

// providerPlansOf is in, the plan types the user set for provider pid
// (T-362): each cleaned, none twice whatever the case; nil follows the
// vendor's (settings.ProviderPlanDefaults).
func providerPlansOf(pid string, in []string) ([]string, error) {
	if strings.TrimSpace(pid) == "" {
		return nil, fmt.Errorf("no provider named")
	}
	if len(in) > 0 && !providerInList(pid) {
		return nil, fmt.Errorf("%q isn't in Providers", pid)
	}
	if len(in) > settings.ProviderPlansMost {
		return nil, fmt.Errorf("a provider lists at most %d plan types", settings.ProviderPlansMost)
	}
	for _, plan := range in {
		if strings.TrimSpace(plan) == "" {
			continue // an empty row is no plan
		}
		if bad := settings.CheckPlan(plan); bad != "" {
			return nil, fmt.Errorf("%q: %s", plan, bad)
		}
	}
	return settings.NormalPlans(in), nil
}

// sharePlans is every provider's plan types as Settings › Growth policy's
// shares name them (T-362): its own (settings.ProviderPlans), else its
// vendor's, with each plan one of its accounts carries that none lists (a
// custom value), in order, by provider id.
func sharePlans() map[string][]string {
	s := settings.Load()
	out := map[string][]string{}
	for _, p := range provider.All() {
		plans := settings.NormalPlans(s.PlansOf(p.ID))
		seen := map[string]bool{}
		for _, x := range plans {
			seen[settings.PlanKey(x)] = true
		}
		add := func(plan string) {
			k := settings.PlanKey(plan)
			if k == "" || seen[k] || settings.CheckPlan(plan) != "" {
				return
			}
			seen[k] = true
			plans = append(plans, plan)
		}
		for _, r := range p.AccountIDs() {
			if r.Key {
				continue
			}
			add(cmp.Or(provider.AccountPlanOf(p.ID, r.User), r.Plan))
		}
		out[p.ID] = plans
	}
	return out
}

// providerLowUse is in, the low use the user set for provider pid
// (T-279): a daily share of its accounts' week, 1 to settings.LowUseMost
// percent; nil for none, which clears it, a provider not in Providers
// too; or why it can't be taken.
func providerLowUse(pid string, in *int) (int, error) {
	if strings.TrimSpace(pid) == "" {
		return 0, fmt.Errorf("no provider named")
	}
	if in == nil {
		return 0, nil
	}
	if !slices.ContainsFunc(provider.All(), func(p provider.Provider) bool { return p.ID == pid }) {
		return 0, fmt.Errorf("%q isn't in Providers", pid)
	}
	if *in < 1 || *in > settings.LowUseMost {
		return 0, fmt.Errorf("an account takes one free user more under 1%% to %d%% a day of its week, not %d", settings.LowUseMost, *in)
	}
	return *in, nil
}
