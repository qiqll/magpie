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

// claudeCtrRunsFor is whether user's runs go in its own container here.
func claudeCtrRunsFor(user string) bool {
	if !claudectr.HostOK || strings.TrimSpace(user) == "" {
		return false
	}
	c, err := claudectr.Load()
	if err != nil || !c.Enabled {
		return false
	}
	_, _, on := c.For(claudeAccountDir(user))
	return on
}

// claudeCtrTake turns the signed-in account's container on, as `magpie
// claude-ctr enable <email>` does, and is the sign-in's error when it
// can't: the account isn't saved then, rather than saved and run on this
// machine with nothing said. An account the file already names keeps its
// entry, on or off: that is the user's own setting. With the containers
// off, nothing is written.
func claudeCtrTake(user string) error {
	if !claudectr.HostOK || strings.TrimSpace(user) == "" {
		return nil
	}
	err := claudectr.Update(func(c *claudectr.Config) error {
		if !c.Enabled {
			return nil
		}
		if _, ok := c.Entry(user); ok {
			return nil
		}
		on := true
		if c.Accounts == nil {
			c.Accounts = map[string]claudectr.Spec{}
		}
		c.Accounts[user] = claudectr.Spec{Enabled: &on}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%s's container couldn't be turned on in %s: %w — nothing was saved; fix the file and sign in again", user, claudectr.Path(), err)
	}
	return nil
}

// errClaudeCtrSwitch refuses to put an account Claude Code runs in its
// own container into Claude Code's own sign-in on this machine, where its
// runs would go instead.
func errClaudeCtrSwitch(user string) error {
	return fmt.Errorf("%s runs in its own container here, so Claude Code can't be signed in to it on this machine: turn its container off first (magpie claude-ctr disable %s)", user, user)
}
