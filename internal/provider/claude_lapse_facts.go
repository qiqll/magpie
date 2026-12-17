package provider

// What the log says beside a Claude account's lapse (logLapsed), for
// telling a sign-in written over, emptied or truly expired apart (T-371):
//
//	sign-in: claude account <account> credentials at lapse: <path> modified <time> size <n> bytes, <what it holds>
//	sign-in: claude account <account> auth status at lapse (exit <n>): "<what it printed>"
//	sign-in: claude account <account> credentials after auth status: <the same, read again>
//
// A file not there or not read, or a Claude Code not asked, is said as
// unknown with why. Neither line holds a token: the file is stat'd and
// read only for whether it holds a sign-in and when that expires, and a
// line of what `claude auth status` printed that may hold a secret
// (logSecret) is left out, saying so. The second line is asked in the
// background (goRead), as the CLI takes seconds and a lapse is found on a
// request's way. Claude Code is run there as the gateway runs it for the
// account: through the account's proxy, never past the user's region
// hold (egress.Hold), and with its nonessential traffic off, so an
// account Anthropic has just refused is seen from no other address. An
// account whose runs are in a container of its own (claudectr) is asked
// in that container, of the Claude Code its runs go to
// (claudeCtrStatusAsk); with the container not up it is unknown, and
// this machine's Claude Code is never asked instead.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/claudectr"
	"github.com/yetone/magpie/internal/egress"
	"github.com/yetone/magpie/internal/netproxy"
	"github.com/yetone/magpie/internal/proc"
	"github.com/yetone/magpie/internal/settings"
)

// claudeLapseStatusWait is how long `claude auth status` is given for the
// lapse's log, as askClaudeStatus gives it.
var claudeLapseStatusWait = 5 * time.Second

// logClaudeLapseFacts logs the credentials file and `claude auth status`
// of the Claude account user, just marked lapsed, in config directory
// dir: "" for Claude Code's own. Called after loginsMu, as logLapsed is.
func logClaudeLapseFacts(user, dir string) {
	log.Printf("sign-in: claude account %s credentials at lapse: %s", logClaudeAccount(user), claudeCredentialsFacts(dir))
	// what the background ask goes by is read here, on the caller's
	// goroutine: a test's fakes are its own until it ends
	ask, said := claudeAuthStatusAsk(user, dir)
	if ask == nil {
		log.Printf("sign-in: claude account %s auth status at lapse%s", logClaudeAccount(user), said)
		return
	}
	goRead(func() {
		log.Printf("sign-in: claude account %s auth status at lapse%s", logClaudeAccount(user), ask())
		// T-381: what the credentials file holds after the ask, beside
		// what it held before: an expiry or a written time that moved,
		// or a sign-in that appeared or went, says whether the ask itself
		// renewed or changed it
		log.Printf("sign-in: claude account %s credentials after auth status: %s", logClaudeAccount(user), claudeCredentialsFacts(dir))
	})
}

// claudeCredentialsFacts is the credentials file of config directory dir
// ("" for Claude Code's own) as the lapse's log says it: its path, time
// and size, and whether it holds a sign-in and until when; no token.
func claudeCredentialsFacts(dir string) string {
	path := claudeCredentialsPath()
	if dir != "" {
		path = filepath.Join(dir, ".credentials.json")
	}
	var keychain string
	if claudeKeychain {
		keychain = " (on this Mac Claude Code reads the keychain before it)"
	}
	fi, err := StatClaudeAccountFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return path + ": unknown (not there)" + keychain
	case err != nil:
		return path + ": unknown (" + logReason(err.Error()) + ")" + keychain
	}
	facts := fmt.Sprintf("%s modified %s size %d bytes", path, fi.ModTime().Format(time.RFC3339), fi.Size())
	b, err := readClaudeState(path)
	if err != nil {
		return facts + ", what it holds unknown (" + logReason(err.Error()) + ")" + keychain
	}
	c, ok := parseClaudeCredentials(b)
	switch {
	case ok && c.OAuth.ExpiresAt > 0:
		facts += ", a sign-in expiring " + time.UnixMilli(c.OAuth.ExpiresAt).Format(time.RFC3339)
	case ok:
		facts += ", a sign-in with no expiry"
	case c.cleared():
		facts += ", its sign-in emptied"
	case c.raw != nil:
		facts += ", no sign-in in it"
	default:
		facts += ", not JSON"
	}
	return facts + keychain
}

// claudeAuthStatusAsk is how `claude auth status --json` of the account
// user is asked in config directory dir ("" for Claude Code's own): ask
// gives what it printed, after the line's " (exit <n>): ", every line that
// may hold a secret left out, or ": unknown (<why>)" when it gave no
// answer. ask is nil when it isn't asked, said then saying why.
func claudeAuthStatusAsk(user, dir string) (ask func() string, said string) {
	switch {
	case settings.AccountDiscoveryOff():
		return nil, ": unknown (account discovery is off)"
	case leftAlone("claude"):
		return nil, ": unknown (Claude Code is left alone)"
	}
	if dir != "" {
		switch inCtr, err := claudeDirRunsInCtr(dir); {
		case err != nil:
			// where its runs go is unknown: never this machine's then
			return nil, ": unknown (not asked: where its runs go is unknown: " + logReason(err.Error()) + ")"
		case inCtr:
			return claudeCtrStatusAsk(user, dir)
		}
	}
	path := claudeExecutable()
	if path == "" {
		return nil, ": unknown (no Claude Code found)"
	}
	env := withoutClaudeWiring(os.Environ())
	if dir != "" {
		env = claudeSignInEnv(os.Environ(), dir)
	}
	env = append(env, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	choice := ProxyOfLogin("claude", user)
	return func() string {
		ctx, cancel := context.WithTimeout(context.Background(), claudeLapseStatusWait)
		defer cancel()
		if err := egress.Hold(ctx, choice); err != nil {
			return ": unknown (not asked: " + logReason(err.Error()) + ")"
		}
		env, err := netproxy.EnvForBunWith(choice, env, true)
		if err != nil {
			return ": unknown (not asked: " + logReason(err.Error()) + ")"
		}
		cmd := proc.ProbeContext(ctx, path, "auth", "status", "--json")
		cmd.Env = env
		if dir != "" {
			cmd.Dir = dir
		}
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil {
			return fmt.Sprintf(": unknown (no answer in %s)", claudeLapseStatusWait)
		}
		return claudeStatusSaid(out, err)
	}, ""
}

// claudeStatusSaid is the lapse's line for what `claude auth status`
// printed, out, and how its run ended, err.
func claudeStatusSaid(out []byte, err error) string {
	code := 0
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		code = exit.ExitCode()
	case err != nil:
		return ": unknown (" + logReason(err.Error()) + ")"
	}
	return fmt.Sprintf(" (exit %d): %s", code, logText(claudeStatusSafe(out)))
}

// claudeCtrAuthStatus runs `claude auth status --json` in the container
// of the saved account whose config directory is configDir, through the
// proxy ctx names, given wait once the container is up, and gives what it
// printed: the Claude Code that account's runs go to. A non-zero exit is
// an *exec.ExitError; any other error says why it wasn't asked (its
// container can't be made or doesn't answer, the region hold, no answer
// in wait), never a run on this machine instead. The gateway, which runs
// the containers, sets it (ClaudeAuthStatusInCtrVia).
var claudeCtrAuthStatus func(ctx context.Context, configDir string, wait time.Duration) ([]byte, error)

// claudeLapseCtrWait bounds a lapse's ask in a container, the container
// made or started first included.
var claudeLapseCtrWait = 2 * time.Minute

// ClaudeAuthStatusInCtrVia sets how a lapse's `claude auth status` runs
// for an account in a container of its own (claudectr).
func ClaudeAuthStatusInCtrVia(f func(ctx context.Context, configDir string, wait time.Duration) ([]byte, error)) {
	claudeCtrAuthStatus = f
}

// ClaudeAuthStatusInCtrSet is whether ClaudeAuthStatusInCtrVia was set:
// the gateway's test that it does.
func ClaudeAuthStatusInCtrSet() bool { return claudeCtrAuthStatus != nil }

// claudeDirRunsInCtr is whether the saved account whose config directory
// is dir runs in a container of its own (claudectr), as the gateway's
// claudeBinaryIn reads it: claude-containers.json alone, whatever the
// host. On a host that runs no containers such an account's runs are
// refused (Ensure), so its lapse is never asked of this machine's Claude
// Code either. err is a file that can't be read, where its runs go
// unknown.
func claudeDirRunsInCtr(dir string) (bool, error) {
	c, err := claudectr.Load()
	if err != nil {
		return false, err
	}
	_, _, on := c.For(dir)
	return on, nil
}

// claudeCtrStatusAsk is claudeAuthStatusAsk for an account in a container
// of its own: asked of the Claude Code in it, as its runs are, through
// the account's proxy. A container not up is said as unknown, and this
// machine's Claude Code is never asked instead (T-371).
func claudeCtrStatusAsk(user, dir string) (ask func() string, said string) {
	run := claudeCtrAuthStatus
	if run == nil {
		return nil, ": unknown (not asked: it runs in its container, and nothing here runs the containers)"
	}
	return func() string {
		ctx, cancel := context.WithTimeout(ViaLogin(context.Background(), "claude", user), claudeLapseCtrWait)
		defer cancel()
		type answer struct {
			out []byte
			err error
		}
		// making or starting the container waits on it, past ctx: the
		// log says so at the bound and the ask ends on its own
		got := make(chan answer, 1)
		go func() {
			out, err := run(ctx, dir, claudeLapseStatusWait)
			got <- answer{out, err}
		}()
		var a answer
		select {
		case a = <-got:
		case <-ctx.Done():
			return fmt.Sprintf(": unknown (no answer in its container in %s: it was still being made or started)", claudeLapseCtrWait)
		}
		var exit *exec.ExitError
		if a.err != nil && !errors.As(a.err, &exit) {
			return ": unknown (not asked in its container: " + logReason(a.err.Error()) + ")"
		}
		return claudeStatusSaid(a.out, a.err)
	}, ""
}

// claudeStatusSafe is what `claude auth status` printed on one line, each
// line of it that may hold a secret left out and saying so.
func claudeStatusSafe(out []byte) string {
	var kept []string
	for _, l := range strings.Split(string(out), "\n") {
		l = strings.TrimSpace(l)
		switch {
		case l == "":
			continue
		case logSecret.MatchString(l):
			l = "(a line left out: it may hold a secret)"
		}
		kept = append(kept, l)
	}
	return strings.Join(kept, " ")
}
