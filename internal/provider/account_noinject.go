package provider

// A Codex account whose requests go without magpie adding Codex's own
// instructions (AccountNoInject): codexBody otherwise adds the model's
// Codex instructions — its instructions_template, as Codex CLI sends it —
// to every request on a ChatGPT account, which is about 4K input tokens a
// request the client never wrote. With the switch on for an account, its
// requests keep the client's own instructions and input as sent and
// nothing of Codex's is added; the rest of the shaping codexBody does
// stays. Kept per account by its name in lower case, like its other
// settings; an account with none gets Codex's own instructions as before.

import (
	"fmt"
	"maps"
)

// AccountNoInject is whether requests on the account user of p are sent
// without Codex's instructions added (AccountNoInject). An account not had
// from All or AlsoOn (made afresh by its sign-in) carries none of the
// provider's settings: they are read from providers.json then.
func (p Provider) AccountNoInject(user string) bool {
	m := p.AccountNoInjects
	if m == nil {
		if s, ok := storedPicks(p.ID); ok {
			m = s.AccountNoInjects
		}
	}
	return m[accountKey(user)]
}

// AccountNoInjectOf is AccountNoInject of the provider id, false when there
// is none.
func AccountNoInjectOf(id, user string) bool {
	if s, ok := storedPicks(id); ok {
		return s.AccountNoInjects[accountKey(user)]
	}
	return false
}

// SetAccountNoInject sets whether requests on the Codex account ref of the
// subscription id go without Codex's instructions added (AccountNoInject);
// false is the default, Codex's instructions added as Codex CLI sends them.
func SetAccountNoInject(id, ref string, noInject bool) error {
	p, err := Find(id)
	if err != nil {
		return err
	}
	if p.Account == nil || p.Account.Agent != "codex" || p.IsPlugin() {
		return fmt.Errorf("%s has no Codex accounts: only a Codex account leaves out Codex's instructions", p.Name)
	}
	r, ok := p.accountRef(ref)
	if !ok {
		return fmt.Errorf("%s has no account %q", p.Name, ref)
	}
	k := accountKey(r)
	return editFound(p, func(q *Provider) error {
		m := maps.Clone(q.AccountNoInjects)
		if m == nil {
			m = map[string]bool{}
		}
		if noInject {
			m[k] = true
		} else {
			delete(m, k)
		}
		q.AccountNoInjects = normalAccountNoInject(m)
		return nil
	})
}

// normalAccountNoInject is m as it is kept: keys in lower case, false left
// out; nil for none.
func normalAccountNoInject(m map[string]bool) map[string]bool {
	var out map[string]bool
	for u, on := range m {
		u = accountKey(u)
		if u == "" || !on {
			continue
		}
		if out == nil {
			out = map[string]bool{}
		}
		out[u] = true
	}
	return out
}
