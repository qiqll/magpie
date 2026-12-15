package settings

// The account plan types of a provider (T-362, 需求方 2026-12-15): what an
// account of it can be ("Pro", "Max", "Team"), read by the account editor
// and by the binding policy (Settings › Growth policy), which binds
// accounts by their plan (ProviderPlanShares). A vendor's plans are a
// setting of its own (ProviderPlans) seeded with the ones magpie knows
// (ProviderPlanDefaults), and a plan an account has that none names is
// kept as it is, a custom value, so a vendor's plan magpie hasn't heard of
// is set and bound by all the same.

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// ProviderPlanMost is the longest a plan type is, in characters.
const ProviderPlanMost = 64

// ProviderPlansMost is the most plan types one provider may list.
const ProviderPlansMost = 64

// ProviderPlanDefaults are the plan types magpie knows pid's accounts by
// before the user sets any (ProviderPlans), in the spelling its agent
// reports them in (the vendor's, in lower case); nil for a provider
// magpie tells no plans for, whose plans are the ones its accounts
// report. FreePlan matches a free one whatever its spelling.
func ProviderPlanDefaults(pid string) []string {
	switch pid {
	case "claude":
		return []string{"free", "pro", "max", "ultra", "team", "enterprise"}
	case "codex":
		return []string{"free", "plus", "pro", "team", "business", "enterprise", "edu"}
	case "copilot":
		return []string{"free", "pro", "pro+", "business", "enterprise", "education"}
	case "gemini", "antigravity":
		return []string{"free", "pro", "ultra"}
	}
	return nil
}

// PlansOf is pid's plan types: the ones the user set (ProviderPlans), else
// ProviderPlanDefaults. Not to be written.
func (s Settings) PlansOf(pid string) []string {
	if plans, ok := s.ProviderPlans[pid]; ok {
		return plans
	}
	return ProviderPlanDefaults(pid)
}

// PlanKey is a plan type as ProviderPlanShares names it and an account's
// plan is looked up by: trimmed, its spaces run together, in lower case;
// "" for none.
func PlanKey(plan string) string {
	return strings.ToLower(cleanPlanName(plan))
}

// cleanPlanName is a plan as it is kept: spaces trimmed and run together,
// no control or format characters.
func cleanPlanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// CheckPlan is why plan can't be a plan type, "" when it can: empty once
// cleaned, or over ProviderPlanMost characters. Control and format
// characters are cleaned out, not refused.
func CheckPlan(plan string) string {
	plan = cleanPlanName(plan)
	switch {
	case plan == "":
		return "a plan type is needed"
	case utf8.RuneCountInString(plan) > ProviderPlanMost:
		return "a plan type is at most 64 characters"
	}
	return ""
}

// NormalPlans is plans as they are kept: cleaned, empty and duplicates
// (whatever the case) left out, at most ProviderPlansMost; nil for none.
func NormalPlans(plans []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range plans {
		p = cleanPlanName(p)
		if p == "" || utf8.RuneCountInString(p) > ProviderPlanMost {
			continue
		}
		k := strings.ToLower(p)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, p)
		if len(out) == ProviderPlansMost {
			break
		}
	}
	return out
}

// NormalPlanShares is shares as it is kept: each plan by its PlanKey, each
// share 0 to ShareMost, a plan named twice the fewer users (0, any number,
// the most); a share out of range or a plan that can't be one is refused.
func NormalPlanShares(shares map[string]map[string]int) (map[string]map[string]int, error) {
	var out map[string]map[string]int
	for plan, byTier := range shares {
		k := PlanKey(plan)
		if bad := CheckPlan(plan); bad != "" {
			return nil, &planError{plan: plan, why: bad}
		}
		if len(byTier) == 0 {
			continue
		}
		kept := map[string]int{}
		for tier, n := range byTier {
			if n < 0 || n > ShareMost {
				return nil, &planError{plan: plan, why: "a share is 0 to 1000 users"}
			}
			kept[tier] = n
		}
		if out == nil {
			out = map[string]map[string]int{}
		}
		if was, twice := out[k]; twice {
			kept = fewer(was, kept)
		}
		out[k] = kept
	}
	return out, nil
}

// planError is a plan type, or a share of it, refused.
type planError struct{ plan, why string }

func (e *planError) Error() string { return "plan " + e.plan + ": " + e.why }

// fewer is two shares of one plan after a merge: each tier's fewer users,
// 0 (any number) the most.
func fewer(a, b map[string]int) map[string]int {
	out := map[string]int{}
	for t, n := range a {
		out[t] = n
	}
	for t, n := range b {
		if was, ok := out[t]; !ok || n == 0 || was != 0 && n < was {
			out[t] = n
		}
	}
	return out
}
