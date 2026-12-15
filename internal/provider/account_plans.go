package provider

// An account's plan type of the user's own (T-362, 需求方 2026-12-15): the
// plan an agent reports for an account may be missing, or wrong for what
// the user counts it as ("Pro" on a team seat), and the binding policy
// (gateway --bind=user, Settings › Growth policy) binds accounts by their
// plan. The plan is kept in providers.json beside the account's other
// settings (AccountPlans), by the account's name in lower case; the
// vendor's or plugin's sign-in is never written to. Unset, the account's
// plan is the one its agent says (Account.Plan).

import (
	"fmt"
	"maps"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxAccountPlan bounds an account's plan type, in characters.
const MaxAccountPlan = 64

// cleanAccountPlan is a plan as it is kept: spaces trimmed and run
// together, control and format characters kept out; "" for none.
func cleanAccountPlan(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// normalAccountPlans is m as it is kept: keys in lower case, plans
// cleaned, accounts with none left out; nil for none.
func normalAccountPlans(m map[string]string) map[string]string {
	var out map[string]string
	for u, v := range m {
		u, v = accountKey(u), cleanAccountPlan(v)
		if u == "" || v == "" || utf8.RuneCountInString(v) > MaxAccountPlan {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[u] = v
	}
	return out
}

// AccountPlan is the plan the user set for the account user of p, "" when
// none. As with AccountName, an account made afresh beside the agent's own
// reads it from providers.json.
func (p Provider) AccountPlan(user string) string {
	plans := p.AccountPlans
	if plans == nil {
		if s, ok := storedPicks(p.ID); ok {
			plans = s.AccountPlans
		}
	}
	return plans[accountKey(user)]
}

// PlanOf is the plan a is bound by: the one the user set for it, else the
// one its agent says. "" when neither is known.
func (p Provider) PlanOf(a *Account) string {
	if a == nil {
		return ""
	}
	if plan := p.AccountPlan(a.User); plan != "" {
		return plan
	}
	return a.Plan
}

// AccountPlanOf is the plan the user set for the account user of the
// subscription id, "" when none.
func AccountPlanOf(id, user string) string {
	if user == "" {
		return ""
	}
	if s, ok := storedPicks(id); ok {
		return s.AccountPlans[accountKey(user)]
	}
	return ""
}

// SetAccountPlan sets the plan of the account ref of the subscription id;
// "" takes the user's plan off, so the account follows its agent's again.
func SetAccountPlan(id, ref, plan string) error {
	plan = cleanAccountPlan(plan)
	if n := utf8.RuneCountInString(plan); n > MaxAccountPlan {
		return fmt.Errorf("an account's plan is at most %d characters, not %d", MaxAccountPlan, n)
	}
	p, err := Find(id)
	if err != nil {
		return err
	}
	if p.Account == nil {
		return fmt.Errorf("%s has keys, not signed-in accounts; a key's plan is set in its own row", p.Name)
	}
	r, ok := p.accountRef(ref)
	if !ok {
		return fmt.Errorf("%s has no account %q", p.Name, ref)
	}
	k := accountKey(r)
	// the plans as they are stored when this one is given: another given
	// meanwhile stays (T-094)
	return editFound(p, func(q *Provider) error {
		plans := maps.Clone(q.AccountPlans)
		if plans == nil {
			plans = map[string]string{}
		}
		if plan == "" {
			delete(plans, k)
		} else {
			plans[k] = plan
		}
		q.AccountPlans = normalAccountPlans(plans)
		return nil
	})
}
