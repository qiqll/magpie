package provider

// What the log says beside a Claude account's lapse (logLapsed), for
// telling a sign-in written over, emptied or truly expired apart (T-371):
//
//	sign-in: claude account <account> credentials at lapse: <path> modified <time> size <n> bytes, <what it holds>
//	sign-in: claude account <account> auth status at lapse (exit <n>): "<what it printed>"
//
// A file not there or not read, or a Claude Code not asked, is said as
// unknown with why. Neither line holds a token: the file is stat'd and
// read only for whether it holds a sign-in and when that expires, and a
// line of what `claude auth status` printed that may hold a secret
// (logSecret) is left out, saying so. The second line is asked in the
// background (goRead), as the CLI takes seconds and a lapse is found on a
// request's way.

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
	log.Printf("sign-in: claude account %s credentials at lapse: %s", logName(user), claudeCredentialsFacts(dir))
	goRead(func() {
		log.Printf("sign-in: claude account %s auth status at lapse%s", logName(user), claudeAuthStatusSaid(dir))
	})
}

// claudeLapseDir is the config directory the saved Claude account user
// runs in: "" for the one Claude Code itself holds, which runs in Claude
// Code's own (claudeSavedDir puts it nowhere else).
func claudeLapseDir(user string) string {
	loginsMu.Lock()
	ls := readLogins()
	loginsMu.Unlock()
	for _, l := range ls {
		if l.Agent == "claude" && l.Held && strings.EqualFold(l.User, user) {
			return ""
		}
	}
	return claudeAccountDir(user)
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
	fi, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return path + ": unknown (not there)" + keychain
	case err != nil:
		return path + ": unknown (" + logReason(err.Error()) + ")" + keychain
	}
	facts := fmt.Sprintf("%s modified %s size %d bytes", path, fi.ModTime().Format(time.RFC3339), fi.Size())
	b, err := os.ReadFile(path)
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

// claudeAuthStatusSaid is what `claude auth status --json` printed in
// config directory dir ("" for Claude Code's own), after the line's
// " (exit <n>): ", every line that may hold a secret left out; or
// ": unknown (<why>)" when it wasn't asked or gave no answer.
func claudeAuthStatusSaid(dir string) string {
	switch {
	case settings.AccountDiscoveryOff():
		return ": unknown (account discovery is off)"
	case leftAlone("claude"):
		return ": unknown (Claude Code is left alone)"
	}
	path := claudeExecutable()
	if path == "" {
		return ": unknown (no Claude Code found)"
	}
	ctx, cancel := context.WithTimeout(context.Background(), claudeLapseStatusWait)
	defer cancel()
	cmd := proc.ProbeContext(ctx, path, "auth", "status", "--json")
	if dir == "" {
		cmd.Env = withoutClaudeWiring(os.Environ())
	} else {
		cmd.Dir, cmd.Env = dir, claudeSignInEnv(os.Environ(), dir)
	}
	out, err := cmd.CombinedOutput()
	code := 0
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return fmt.Sprintf(": unknown (no answer in %s)", claudeLapseStatusWait)
	case errors.As(err, &exit):
		code = exit.ExitCode()
	case err != nil:
		return ": unknown (" + logReason(err.Error()) + ")"
	}
	return fmt.Sprintf(" (exit %d): %s", code, logText(claudeStatusSafe(out)))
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
