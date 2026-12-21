package provider

// A Claude account signed in while the accounts' containers are on
// (claudectr, docs/subsystems/claude-containers.md) is saved as one of
// magpie's own, never made Claude Code's own sign-in in ~/.claude: an
// account that sign-in holds runs on this machine, in no container
// (AgentsOwn), so the first account signed in in container mode was the
// one account the containers never covered. Its entry in
// claude-containers.json is turned on with it, as `magpie claude-ctr
// enable` would, so its first run is in its container. Claude Code itself
// is never signed in to an account whose runs are in its container here,
// by any of the ways it can be (a switch, "keep signed in to", "make
// first"): the two are one place at a time.
//
// The hooks in other files are marked "flyingfish: claudectr"
// (internal/gateway's TestCtrHooksPresent).

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/claudectr"
)

// claudeCtrRuns is whether the containers run for a Claude account here:
// this host's, and the file turning them on. A file that can't be read is
// unknown, and counts as on: every saved account's run is refused on such
// a file rather than started on this machine (claudectr.Load), which is
// where ~/.claude's is.
func claudeCtrRuns() bool {
	if !claudectr.HostOK {
		return false
	}
	c, err := claudectr.Load()
	return err != nil || c.Enabled
}

// claudeCtrFor is whether user's runs go in its own container here; err,
// when set, is a file that can't be read, where they go unknown: the
// caller refuses rather than runs them on this machine.
func claudeCtrFor(user string) (bool, error) {
	if !claudectr.HostOK || strings.TrimSpace(user) == "" {
		return false, nil
	}
	c, err := claudectr.Load()
	if err != nil {
		return false, err
	}
	if !c.Enabled {
		return false, nil
	}
	_, _, on := c.For(claudeAccountDir(user))
	return on, nil
}

// ClaudeAccountHere tells what user is among Claude's accounts here, for
// `magpie claude-ctr status` to read an entry of claude-containers.json
// against an account that may have moved or gone since it was written
// (T-383): own, Claude Code itself is signed in to it on this machine
// (ClaudeCodeOwn), whose runs are in no container; saved, magpie holds it;
// known, whether that could be told at all — Claude Code's own sign-in
// unread (ClaudeCodeSignedInUnknown), or logins.json unread (LoginsKnown),
// leaves a missing account possibly only one that couldn't be read, and is
// nothing to report then.
func ClaudeAccountHere(user string) (own, saved, known bool) {
	on, named, read := claudeCodeNow()
	if !read {
		return false, false, false
	}
	if on != "" && claudeCodeNames(named, on, user) {
		return true, false, true
	}
	if !LoginsKnown() {
		return false, false, false
	}
	for _, l := range readLogins() {
		// the whole name: a seat ("me@x.io · Acme") and the personal
		// account of its email are two accounts (T-383 review)
		if l.Agent == "claude" && strings.EqualFold(strings.TrimSpace(l.User), strings.TrimSpace(user)) {
			return false, true, true
		}
	}
	return false, false, true
}

// ClaudeCtrAccountDead says whether the Claude account named user (its
// name in claude-containers.json: its email, a seat's "email · Org", or a
// setup-token account's) can serve no run now: its sign-in lapsed (it has
// to be made again), the user marked it banned or disabled, or it rests
// after Anthropic answered authentication_failed (Login.Lapsed, Unusable).
// The reconcile loop stops such an account's container, not removes it,
// until the account can serve again (claudectr.Reconcile). It reads
// logins.json as kept: a file never read yet (nothing known), or an
// account not saved, is not dead — no container is stopped on a guess;
// read before, a failed read keeps the accounts read before. Unlike the
// run path (claudeSavedDir) it doesn't sync an account's folder first: a
// credential newer than logins.json may stop the container once, and the
// next run syncs it and starts it again.
func ClaudeCtrAccountDead(user string) bool {
	user = strings.TrimSpace(user)
	if user == "" {
		return false
	}
	ls := sharedLogins()
	i := -1
	for j := range ls {
		if ls[j].Agent == "claude" && strings.EqualFold(strings.TrimSpace(ls[j].User), user) {
			i = j
		}
	}
	if i < 0 {
		return false
	}
	return ls[i].unusable() || claudeSignedOut(ls[i]) != ""
}

// ClaudeAccountsSaved names the saved Claude accounts word names: name, the
// account saved under that whole name ("me@x.com · Acme", a setup-token
// account's "Claude setup-token 1a2b…", which is no email at all, T-384),
// and seats, the saved Team or Enterprise seats the bare email word names,
// of which several leave the account unknown to the caller. A seat's whole
// name never names the personal account of its email: the two are two
// accounts, so the seats are asked only for a bare email. Read from
// logins.json as saved, nothing synced or written. known says whether the
// saved accounts could be read: false means a word missing from the list
// may be one that couldn't be read, not no account.
func ClaudeAccountsSaved(word string) (name string, seats []string, known bool) {
	word = strings.TrimSpace(word)
	if !LoginsKnown() {
		return "", nil, false
	}
	if word == "" {
		return "", nil, true
	}
	ls := readLogins()
	for _, l := range ls {
		if l.Agent == "claude" && strings.EqualFold(strings.TrimSpace(l.User), word) {
			return l.User, nil, true
		}
	}
	if strings.Contains(word, " · ") {
		return "", nil, true
	}
	for _, l := range ls {
		email, _, seat := strings.Cut(strings.TrimSpace(l.User), " · ")
		if l.Agent == "claude" && seat && strings.EqualFold(strings.TrimSpace(email), word) && !slices.Contains(seats, l.User) {
			seats = append(seats, l.User)
		}
	}
	slices.Sort(seats)
	return "", seats, true
}

// claudeCtrTake turns the signed-in account's container on, as `magpie
// claude-ctr enable <email>` does, and is the sign-in's error when it
// can't: the account isn't saved then, rather than saved and run on this
// machine with nothing said. An account the file already names keeps its
// entry, on or off: that is the user's own setting. env are the settings
// the sign-in in a container named for the account (TZ, LANG from the
// page): the account's container's as the sign-in's was, written into its
// entry (merged into one the file already names, the rest of it kept).
// The account's own name only: a seat of its email is another account.
// With the containers off, nothing is written. added says the entry is
// this call's to take back (claudeCtrDrop), should the account not be
// saved after all.
func claudeCtrTake(user string, env map[string]string) (added bool, err error) {
	if !claudectr.HostOK || strings.TrimSpace(user) == "" {
		return false, nil
	}
	if c, lerr := claudectr.Load(); lerr == nil && !c.Enabled {
		// the feature off: no lock taken, nothing written; a file that
		// can't be read is Update's error to report below
		return false, nil
	}
	err = claudectr.Update(func(c *claudectr.Config) error {
		if !c.Enabled {
			return nil
		}
		key := claudectr.AccountKey(user)
		for k := range c.Accounts {
			if claudectr.AccountKey(k) == key {
				if len(env) == 0 {
					return nil
				}
				s := c.Accounts[k]
				merged := maps.Clone(s.Env)
				if merged == nil {
					merged = map[string]string{}
				}
				for ek, ev := range env {
					if ev = strings.TrimSpace(ev); ev != "" {
						merged[ek] = ev
					}
				}
				s.Env = merged
				c.Accounts[k] = s
				return nil
			}
		}
		on := true
		if c.Accounts == nil {
			c.Accounts = map[string]claudectr.Spec{}
		}
		kept := map[string]string{}
		for ek, ev := range env {
			if ev = strings.TrimSpace(ev); ev != "" {
				kept[ek] = ev
			}
		}
		if len(kept) == 0 {
			kept = nil
		}
		c.Accounts[user] = claudectr.Spec{Enabled: &on, Env: kept}
		added = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("%s's container couldn't be turned on in %s: %w — nothing was saved; fix the file and sign in again", user, claudectr.Path(), err)
	}
	return added, nil
}

// claudeCtrDrop takes back the entry claudeCtrTake added, for an account
// the sign-in didn't save after all: the entry alone would run that
// account in a container, or keep Claude Code off it, unasked.
func claudeCtrDrop(user string) {
	if !claudectr.HostOK {
		return
	}
	_ = claudectr.Update(func(c *claudectr.Config) error {
		key := claudectr.AccountKey(user)
		for k := range c.Accounts {
			if claudectr.AccountKey(k) == key {
				delete(c.Accounts, k)
			}
		}
		return nil
	})
}

// errClaudeCtrSwitch refuses to put an account Claude Code runs in its
// own container into Claude Code's own sign-in on this machine, where its
// runs would go instead.
func errClaudeCtrSwitch(user string) error {
	return fmt.Errorf("%s runs in its own container here, so Claude Code can't be signed in to it on this machine: turn its container off first (magpie claude-ctr disable %q)", user, user)
}

// errClaudeCtrUnknown refuses a change of where Claude Code's sign-in goes
// while where the account's runs go can't be told: a file that can't be
// read is never "off" (claudectr.Load).
func errClaudeCtrUnknown(user string, err error) error {
	return fmt.Errorf("%s: %v, so where its runs go is unknown: fix %s before signing Claude Code in to it", user, err, claudectr.Path())
}

// claudeCtrNotOnHost is whether user's runs must not be Claude Code's own
// on this machine: in its own container here, or where they go is unknown
// (a file that can't be read, which every saved account's run is refused
// on). What can't be told is not "off".
func claudeCtrNotOnHost(user string) bool {
	on, err := claudeCtrFor(user)
	return on || err != nil
}
