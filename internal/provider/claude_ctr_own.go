package provider

// A Claude account signed in while the accounts' containers are on
// (claudectr, docs/subsystems/claude-containers.md) is saved as one of
// magpie's own, never made Claude Code's own sign-in in ~/.claude: an
// account that sign-in holds runs on this machine, in no container
// (AgentsOwn), so the first account signed in in container mode was the
// one account the containers never covered. Its entry in
// claude-containers.json is turned on with it, as `magpie claude-ctr
// enable` would, so its first run is in its container.

import (
	"log"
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

// claudeCtrTake turns the signed-in account's container on, as `magpie
// claude-ctr enable <email>` does. An account the file already names
// keeps its entry, on or off: that is the user's own setting. A file that
// can't be read, or that leaves the containers off, has its account saved
// and run on this machine, as before.
func claudeCtrTake(user string) {
	if !claudectr.HostOK || strings.TrimSpace(user) == "" {
		return
	}
	c, err := claudectr.Load()
	if err != nil || !c.Enabled {
		return
	}
	key := claudectr.AccountKey(user)
	for k := range c.Accounts {
		if strings.EqualFold(k, user) || claudectr.AccountKey(k) == key {
			return
		}
	}
	on := true
	if c.Accounts == nil {
		c.Accounts = map[string]claudectr.Spec{}
	}
	c.Accounts[user] = claudectr.Spec{Enabled: &on}
	if err := claudectr.Save(c); err != nil {
		log.Printf("claude-ctr: %s's container not turned on: %v (its runs stay on this machine)", user, err)
	}
}
