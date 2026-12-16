package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/claudectr"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

const claudeCtrUsage = "usage: magpie claude-ctr [status]                   the Claude accounts that run in containers of their own, and their containers\n" +
	"       magpie claude-ctr enable <account>           run a saved Claude account's Claude Code in its own container (turns the containers on)\n" +
	"       magpie claude-ctr disable [<account>]        an account's runs back on this machine, an entry whose account is gone taken away; with no account, every account's\n" +
	"       magpie claude-ctr recreate <account>         remove the account's container; its next run makes it again from claude-containers.json\n" +
	"       magpie claude-ctr image build                build the image the containers are made from\n" +
	"       magpie claude-ctr tools update [--magpie <file>]   download the newest Claude Code for Linux, and put a Linux magpie of this version beside it\n" +
	"An account is named by its email, by a Team or Enterprise seat's whole name, or by a setup-token account's name as magpie saved it (\"Claude setup-token …\").\n" +
	"The settings are in claude-containers.json beside settings.json (docs/subsystems/claude-containers.md)."

// claudeCtrCmd: magpie claude-ctr. A saved Claude account's runs in a
// container of its own (claudectr): a Linux host with rootless docker,
// the owner's call of 2026-12-07.
func claudeCtrCmd(args []string) error {
	defer claudectr.CloseGuards()
	if len(args) == 0 {
		return claudeCtrStatus()
	}
	switch args[0] {
	case "status":
		if len(args) > 1 {
			return fmt.Errorf("magpie claude-ctr status takes nothing\n%s", claudeCtrUsage)
		}
		return claudeCtrStatus()
	case "enable":
		if len(args) != 2 || !claudeCtrWord(args[1]) {
			return fmt.Errorf("magpie claude-ctr enable takes the account's name\n%s", claudeCtrUsage)
		}
		// Claude Code's own sign-in on this machine (T-383), by the name
		// given: an entry of a seat of its email is not what was asked for
		if word := strings.TrimSpace(args[1]); provider.ClaudeCodeOwn(word) {
			return errClaudeCtrOwn(word)
		}
		name, err := claudeCtrAccount(args[1])
		if errors.Is(err, errClaudeCtrNoAccount) && provider.ClaudeCodeSignedInUnknown() {
			// Claude Code's own sign-in unread: the account may be that one,
			// whose runs are here, in no container; never "no such account"
			// on a guess (T-383)
			return errClaudeCtrOwnUnknown(strings.TrimSpace(args[1]))
		}
		if err != nil {
			return err
		}
		return claudeCtrSet(name, true)
	case "disable":
		switch {
		case len(args) == 1:
			return claudeCtrSet("", false)
		case len(args) == 2 && claudeCtrWord(args[1]):
			name, err := claudeCtrAccount(args[1])
			if err != nil {
				return err
			}
			return claudeCtrSet(name, false)
		}
		return fmt.Errorf("magpie claude-ctr disable takes an account's name or nothing\n%s", claudeCtrUsage)
	case "recreate":
		if len(args) != 2 || !claudeCtrWord(args[1]) {
			return fmt.Errorf("magpie claude-ctr recreate takes the account's name\n%s", claudeCtrUsage)
		}
		name, err := claudeCtrAccount(args[1])
		if err != nil {
			return err
		}
		return claudeCtrRecreate(name)
	case "image":
		if len(args) != 2 || args[1] != "build" {
			return fmt.Errorf("magpie claude-ctr image takes build\n%s", claudeCtrUsage)
		}
		c, err := claudectr.Load()
		if err != nil {
			return err
		}
		if err := claudectr.BuildImage(context.Background(), c); err != nil {
			return err
		}
		fmt.Println(green.Render("✓"), "built", c.DefaultImage())
		return nil
	case "tools":
		return claudeCtrTools(args[1:])
	case "-h", "--help", "help":
		fmt.Println(claudeCtrUsage)
		return nil
	}
	return fmt.Errorf("magpie claude-ctr: unknown %q\n%s", args[0], claudeCtrUsage)
}

// claudeCtrWord: word is an account's name, not a flag and not nothing.
func claudeCtrWord(word string) bool {
	word = strings.TrimSpace(word)
	return word != "" && !strings.HasPrefix(word, "-")
}

// claudeCtrAccount is the account word names, as magpie has it: the key of
// its entry in claude-containers.json (a Team or Enterprise seat named by
// its email alone too), else the name its Claude sign-in is saved under. A
// setup-token account's name is no email, and is found here as any other
// (T-384). A word that names no account, or three seats of one email, is an
// error, and nothing is written.
func claudeCtrAccount(word string) (string, error) {
	word = strings.TrimSpace(word)
	c, err := claudectr.Load()
	if err != nil {
		return "", err
	}
	if key, ok := c.Entry(word); ok {
		return key, nil
	}
	names, known := provider.ClaudeAccountsNamed(word)
	switch {
	case len(names) == 1:
		return names[0], nil
	case len(names) > 1:
		return "", fmt.Errorf("%s names %d accounts (%s): give the account's whole name", word, len(names), strings.Join(names, ", "))
	}
	// entries of the file that are seats of the email, when magpie holds no
	// account of it: two of them are two accounts, and which is meant is
	// unknown
	if seats := c.SeatEntries(word); len(seats) > 1 {
		return "", fmt.Errorf("%s names %d accounts (%s): give the account's whole name", word, len(seats), strings.Join(seats, ", "))
	}
	if !known {
		if settings.AccountDiscoveryOff() {
			return "", fmt.Errorf("%s can't be looked up: magpie's account discovery is off (Settings), so the accounts saved are not read", word)
		}
		return "", fmt.Errorf("%s can't be looked up: magpie's saved Claude accounts (logins.json) can't be read", word)
	}
	return "", fmt.Errorf("%w: magpie has none saved (`magpie accounts` lists the saved ones), and %s has no entry for it", errClaudeCtrNoAccount, word)
}

// errClaudeCtrNoAccount: the word names no account magpie has, neither an
// entry of claude-containers.json nor a saved Claude sign-in. Only that
// one: a file or logins.json that can't be read is another error, and
// enable says so rather than that the account is missing.
var errClaudeCtrNoAccount = errors.New("no Claude account is named")

// claudeCtrSet turns an account's container on or off (an account of "" with
// off: all of them), keeping the file's other settings. The account is
// claudeCtrAccount's name, so it is the entry's key or a saved account's.
// Turning off an entry whose account is gone takes it away, rather than
// leaving it to say no such account any more for ever (T-383).
func claudeCtrSet(email string, on bool) error {
	name := strings.TrimSpace(email)
	gone := false
	if email != "" {
		c, err := claudectr.Load()
		if err != nil {
			return err
		}
		if key, ok := c.Entry(email); ok {
			name = key
		}
		own, saved, known := provider.ClaudeAccountHere(name)
		if on {
			// Claude Code's own sign-in on this machine (T-383): the
			// account in ~/.claude, whose runs are here, in no container,
			// until Claude Code lets go of it.
			if own || provider.ClaudeCodeOwn(email) {
				return errClaudeCtrOwn(name)
			}
			// its sign-in unread: whether this is the account Claude Code
			// holds is unknown, never "no", and no entry is made on a guess
			if provider.ClaudeCodeSignedInUnknown() {
				return errClaudeCtrOwnUnknown(name)
			}
			// magpie in a container whose folders docker's host sees
			// elsewhere: no account turned on to fail every run
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			err = claudectr.HostReady(ctx, c)
			cancel()
			if err != nil {
				return fmt.Errorf("%s isn't turned on: %w", email, err)
			}
		} else {
			// no such account any more: nothing is left to run its entry
			gone = known && !saved && !own
		}
	}
	if err := claudectr.Update(func(c *claudectr.Config) error {
		if email == "" {
			c.Enabled = false
			return nil
		}
		if on {
			c.Enabled = true
		}
		key, ok := c.Entry(email)
		if !ok {
			if seats := c.SeatEntries(email); len(seats) > 1 {
				return fmt.Errorf("%s names %d accounts (%s): give the account's whole name", email, len(seats), strings.Join(seats, ", "))
			}
			key = name
		}
		name = key
		if gone {
			delete(c.Accounts, key)
			return nil
		}
		if c.Accounts == nil {
			c.Accounts = map[string]claudectr.Spec{}
		}
		s := c.Accounts[key]
		v := on
		s.Enabled = &v
		c.Accounts[key] = s
		return nil
	}); err != nil {
		return err
	}
	switch {
	case email == "":
		fmt.Println(green.Render("✓"), "every Claude account runs on this machine again", muted.Render("("+claudectr.Path()+")"))
	case gone:
		fmt.Println(green.Render("✓"), name, "is no account any more: its entry is taken away", muted.Render("("+claudectr.Path()+")"))
	case on:
		fmt.Println(green.Render("✓"), name, "runs in its own container from its next run", muted.Render("("+claudectr.Path()+")"))
	default:
		fmt.Println(green.Render("✓"), name, "runs on this machine again", muted.Render("("+claudectr.Path()+")"))
	}
	return nil
}

// errClaudeCtrOwn refuses to run Claude Code's own sign-in in a container:
// that sign-in is Claude Code's, in ~/.claude, and the account in it runs on
// this machine, in no container, until Claude Code lets go of it (T-383).
func errClaudeCtrOwn(user string) error {
	return fmt.Errorf("%s is Claude Code's own sign-in on this machine, so its runs can't be moved into a container: sign Claude Code out of it first (/logout there), then sign in again with the containers on and signIn: container in %s — magpie saves that sign-in as its own, and turns its container on with it", user, claudectr.Path())
}

// errClaudeCtrOwnUnknown refuses to turn an entry on while Claude Code's own
// sign-in can't be read: whether the account is the one it holds is unknown,
// and an entry made on a guess would keep Claude Code off an account that
// runs on this machine (T-383).
func errClaudeCtrOwnUnknown(user string) error {
	return fmt.Errorf("%s isn't turned on: Claude Code's own sign-in on this machine can't be read (the keychain item, or `claude auth status`), so whether the account is the one it holds is unknown — no entry is made on a guess", user)
}

func claudeCtrRecreate(email string) error {
	c, err := claudectr.Load()
	if err != nil {
		return err
	}
	// by its name alone: a container is removed whatever the tools or
	// the settings are now
	if key, ok := c.Entry(email); ok {
		email = key
	}
	t := claudectr.ContainerOf(c, email)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := t.Recreate(ctx); err != nil {
		return err
	}
	fmt.Println(green.Render("✓"), "removed", t.Name, muted.Render("(made again by "+email+"'s next run)"))
	return nil
}

func claudeCtrTools(args []string) error {
	if len(args) == 0 || args[0] != "update" {
		return fmt.Errorf("magpie claude-ctr tools takes update\n%s", claudeCtrUsage)
	}
	from := ""
	for rest := args[1:]; len(rest) > 0; rest = rest[1:] {
		switch {
		case rest[0] == "--magpie" && len(rest) > 1:
			from, rest = rest[1], rest[1:]
		default:
			return fmt.Errorf("magpie claude-ctr tools update: unknown %q\n%s", rest[0], claudeCtrUsage)
		}
	}
	fmt.Println("downloading the newest Claude Code for Linux into", claudectr.ToolsDir(), "…")
	v, err := claudectr.UpdateTools(context.Background(), gateway.Version, from, nil)
	if err != nil {
		return err
	}
	fmt.Println(green.Render("✓"), "Claude Code", v, "and magpie", gateway.Version, "for the containers", muted.Render("("+claudectr.ToolsDir()+")"))
	return nil
}

func claudeCtrStatus() error {
	c, err := claudectr.Load()
	if err != nil {
		return err
	}
	on := "off"
	if c.Enabled {
		on = "on"
	}
	fmt.Println("Claude accounts in containers:", on, muted.Render("("+claudectr.Path()+")"))
	if !claudectr.HostOK {
		fmt.Println(muted.Render("  this machine runs none: a Linux host only"))
	} else if err := claudectr.HostReady(context.Background(), c); err != nil {
		fmt.Println(muted.Render("  this magpie runs none: " + err.Error()))
	}
	if c.SignIn == "container" {
		fmt.Println(muted.Render("  a new account signs in in a container of its own (signIn), its page's code pasted"))
	}
	if len(c.Accounts) == 0 {
		fmt.Println(muted.Render("  no account (magpie claude-ctr enable <email>)"))
		return nil
	}
	emails := make([]string, 0, len(c.Accounts))
	for e := range c.Accounts {
		emails = append(emails, e)
	}
	slices.Sort(emails)
	for _, e := range emails {
		t := claudectr.ContainerOf(c, e)
		dir := filepath.Join("claude-accounts", claudectr.AccountKey(e))
		_, _, enabled := c.For(dir)
		// an account Claude Code itself is signed in to runs on this
		// machine, in no container, whatever the file says of one: a
		// sign-in made before the containers were on left its entry on
		// (T-383). An entry whose account has been removed runs nothing
		// anywhere, and `magpie claude-ctr disable` takes it away.
		own, saved, known := provider.ClaudeAccountHere(e)
		switch {
		case own:
			fmt.Printf("  %s  %s %s\n", e, "Claude Code itself is signed in to it:", muted.Render("runs on this machine"))
			continue
		case known && !saved:
			fmt.Printf("  %s  %s  %s\n", e, muted.Render("no such account any more"), muted.Render("(magpie claude-ctr disable "+cmdArg(e)+")"))
			continue
		case !enabled:
			fmt.Printf("  %s  %s  %s\n", e, muted.Render("on this machine"), claudeCtrState(t))
			continue
		}
		fmt.Printf("  %s  %s  %s\n", e, t.Name, claudeCtrState(t))
		if _, err := claudectr.NewTarget(c, dir, "", gateway.Version); err != nil {
			fmt.Printf("    %s\n", err)
		}
	}
	return nil
}

// claudeCtrState is docker's word for the container's state.
func claudeCtrState(t *claudectr.Target) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := t.State(ctx)
	switch {
	case err != nil:
		return err.Error()
	case st == "":
		return muted.Render("not made yet")
	}
	return st
}

// cmdArg is name as a shell takes it whole: a seat's "me@x.io · Acme"
// stays one word, and nothing in it is run.
func cmdArg(name string) string {
	return "'" + strings.ReplaceAll(name, "'", `'\''`) + "'"
}

// ctrRunSaid is what `magpie claude-code runs` says of a run in an
// account's container: which one, and its Claude Code's pid there (the
// pid before it is the shim's on this machine).
func ctrRunSaid(r gateway.ClaudeRun) []string {
	if r.Container == "" {
		return nil
	}
	s := "in " + r.Container
	if r.CtrPID > 0 {
		s += fmt.Sprintf(", pid %d there", r.CtrPID)
	}
	return []string{s}
}
