package provider

// The renewal the user recorded for an account (T-363, 需求方
// 2026-12-15): whether the account's paid period is renewed, not renewed
// yet or expired, and when it was renewed, beside the opening date that
// works the vendor's 30 days out (AccountOpened, T-154). The dates alone
// can't tell a period paid again or an account the vendor has ended, and
// the user's word is kept as it is.

import (
	"fmt"
	"time"

	"github.com/yetone/magpie/internal/renewal"
)

// normalAccountRenewals is m as it is kept: keys in lower case, a renewal
// with a state magpie knows normalised, an account with nothing recorded
// left out; nil for none. A time out of bounds is kept, not dropped: it
// was taken when it was set, and a clock set back since must not lose what
// the user recorded.
func normalAccountRenewals(m map[string]renewal.Renewal) map[string]renewal.Renewal {
	var out map[string]renewal.Renewal
	for u, r := range m {
		u = accountKey(u)
		switch r.State {
		case "", renewal.Renewed, renewal.Unrenewed, renewal.Expired:
		default:
			continue
		}
		r = renewal.NormalRenewal(r)
		if u == "" || r.IsZero() {
			continue
		}
		if out == nil {
			out = map[string]renewal.Renewal{}
		}
		out[u] = r
	}
	return out
}

// SetAccountRenewal keeps r as the renewal of the account ref of the
// subscription id (AccountRenewals, T-363); one with nothing recorded
// takes it off. A renewal renewal.CheckRenewal refuses is refused. Written
// on the record as it is stored then (editStored), so another setting set
// meanwhile stays; nothing else changes.
func SetAccountRenewal(id, ref string, r renewal.Renewal) error {
	p, err := Find(id)
	if err != nil {
		return err
	}
	if p.Account == nil {
		return fmt.Errorf("%s has keys, not subscription accounts", p.Name)
	}
	acct, ok := p.accountRef(ref)
	if !ok {
		return fmt.Errorf("%s has no account %q", p.Name, ref)
	}
	if err := renewal.CheckRenewal(r, time.Now()); err != nil {
		return err
	}
	r = renewal.NormalRenewal(r)
	k := accountKey(acct)
	return editStored(p.ID, func(q *Provider) bool {
		m := normalAccountRenewals(q.AccountRenewals)
		if was, had := m[k]; (r.IsZero() && !had) || (had && was == r) {
			return false
		}
		if r.IsZero() {
			delete(m, k)
		} else {
			if m == nil {
				m = map[string]renewal.Renewal{}
			}
			m[k] = r
		}
		q.AccountRenewals = normalAccountRenewals(m)
		return true
	})
}

// AccountRenewalOf is the renewal recorded for the account user of the
// subscription id (AccountRenewals), and whether one is.
func AccountRenewalOf(id, user string) (renewal.Renewal, bool) {
	if s, ok := storedPicks(id); ok {
		r, had := s.AccountRenewals[accountKey(user)]
		return r, had
	}
	return renewal.Renewal{}, false
}
