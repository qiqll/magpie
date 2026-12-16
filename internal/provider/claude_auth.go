package provider

// A Claude sign-in Anthropic refused. Claude Code refreshes the sign-ins it
// runs on itself; when Anthropic refuses a refresh (invalid_grant), Claude
// Code empties the tokens where it keeps them (Claude Code 2.1.x), and each
// run on that sign-in fails with "OAuth session expired and could not be
// refreshed" until the account is signed in again. Waiting doesn't mend it,
// so magpie doesn't rest the account and try it again: it keeps the refusal
// on the saved login, for the credential it was made on (Refused), and
// passes over the login while it still has that credential. A credential
// changed since — Claude Code refreshed it after all, or the account was
// signed in again — is not the one refused.

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
)

// claudeAuthLapse is why a saved Claude account whose credential Anthropic
// refused can't be used.
const claudeAuthLapse = "Claude Code could not authenticate this account; sign in again in magpie"

// ClaudeSignInRequired says message is Claude Code's, or magpie's, word that
// a Claude sign-in is gone and has to be made again: not a failure of the
// moment, as a network error or another Claude Code holding the refresh is
// ("Failed to refresh OAuth token: another Claude Code process is
// refreshing it").
func ClaudeSignInRequired(message string) bool {
	for _, text := range []string{
		"OAuth session expired and could not be refreshed", // Claude Code: its refresh refused
		"OAuth token revoked",                              // Claude Code: Anthropic revoked it
		"OAuth access token has been revoked",              // Anthropic's own 401
		claudeAuthLapse, claudeLogoutLapse, claudeGoneLapse,
	} {
		if strings.Contains(message, text) {
			return true
		}
	}
	return false
}

// version tells a credential from the one it is refreshed to: a refresh
// replaces both tokens.
func (c claudeCredentials) version() string {
	sum := sha256.Sum256([]byte(c.OAuth.AccessToken + "\x00" + c.OAuth.RefreshToken))
	return hex.EncodeToString(sum[:])
}

// cleared says c is a sign-in Claude Code emptied, as it does one whose
// refresh Anthropic refused: it reads an empty refresh token as no sign-in.
func (c claudeCredentials) cleared() bool {
	o, _ := c.raw["claudeAiOauth"].(map[string]any)
	rt, ok := o["refreshToken"].(string)
	return ok && rt == "" && c.OAuth.AccessToken == ""
}

func claudeLoginVersion(l savedLogin) string {
	if f := claudeAuthOf(l.Auth); f.ok {
		return f.version
	}
	if tok := claudeSetupToken(l.Auth); tok != "" {
		return claudeTokenVersion(tok)
	}
	return ""
}

// claudeAuthFacts is what claudeSignedOut and claudeLoginVersion read of a
// saved sign-in: whether it parses as one (parseClaudeCredentials), and
// its version.
type claudeAuthFacts struct {
	ok      bool
	version string
}

// claudeAuthKept keeps claudeAuthFacts by the sign-in's bytes. Both are
// read for every saved Claude account on each Providers poll, and parsing
// each sign-in whole for them was 15 MB of what forty polls allocated with
// real accounts. The bytes change only when the account is signed in or
// refreshed; at most claudeAuthKeep are kept.
var claudeAuthKept struct {
	sync.Mutex
	m map[string]claudeAuthFacts
}

const claudeAuthKeep = 64

func claudeAuthOf(auth []byte) claudeAuthFacts {
	claudeAuthKept.Lock()
	f, hit := claudeAuthKept.m[string(auth)]
	claudeAuthKept.Unlock()
	if hit {
		return f
	}
	if c, ok := parseClaudeCredentials(auth); ok {
		f = claudeAuthFacts{ok: true, version: c.version()}
	}
	claudeAuthKept.Lock()
	if claudeAuthKept.m == nil || len(claudeAuthKept.m) >= claudeAuthKeep {
		claudeAuthKept.m = map[string]claudeAuthFacts{}
	}
	claudeAuthKept.m[string(auth)] = f
	claudeAuthKept.Unlock()
	return f
}

// ClaudeLoginVersion is the credential the saved Claude account user has
// now, which a run started on it goes by (NoteClaudeSignInFailure).
func ClaudeLoginVersion(user string) string {
	loginsMu.Lock()
	defer loginsMu.Unlock()
	for _, l := range readLogins() {
		if l.Agent == "claude" && strings.EqualFold(l.User, user) {
			return claudeLoginVersion(l)
		}
	}
	return ""
}

// refuseClaudeLogin keeps on l that Anthropic refused its credential
// version, and says whether that changed l.
func refuseClaudeLogin(l *savedLogin, version string) bool {
	if version == "" || l.Refused == version && l.Lapsed == claudeAuthLapse {
		return false
	}
	l.Lapsed, l.Refused = claudeAuthLapse, version
	return true
}

// NoteClaudeSignInFailure keeps a run's refusal on the saved Claude account
// user, when the run started on the credential the account still has
// (version): one started on an older credential says nothing of this one.
// The run's own error stays in the request's trace, and is logged when the
// account is first passed over for it.
func NoteClaudeSignInFailure(user, version, message string) {
	if !ClaudeSignInRequired(message) {
		return
	}
	if who, held := refuseClaudeVersionOf(user, version); who != "" {
		// after the lock: the log's writer can block (a journal's pipe)
		logLapsed("claude", who, claudeAuthLapse, 0, "Anthropic refused its sign-in; Claude Code said: "+logReason(message))
		// the one Claude Code itself holds runs in Claude Code's own
		// folder (claudeSavedDir puts it nowhere else)
		dir := ""
		if !held {
			dir = claudeAccountDir(who)
		}
		logClaudeLapseFacts(who, dir)
	}
}

// refuseClaudeVersion keeps the refusal on the saved account user, while
// it has the credential version, and is the account's name when it was
// kept now: "" when it had been already, or couldn't be written.
func refuseClaudeVersion(user, version string) string {
	who, _ := refuseClaudeVersionOf(user, version)
	return who
}

// refuseClaudeVersionOf is refuseClaudeVersion, and whether the account
// is the one Claude Code itself holds.
func refuseClaudeVersionOf(user, version string) (who string, held bool) {
	loginsMu.Lock()
	defer loginsMu.Unlock()
	ls := readLogins()
	for i := range ls {
		if ls[i].Agent == "claude" && strings.EqualFold(ls[i].User, user) && claudeLoginVersion(ls[i]) == version {
			if refuseClaudeLogin(&ls[i], version) && writeLogins(ls) == nil {
				return ls[i].User, ls[i].Held
			}
			return "", false
		}
	}
	return "", false
}

// claudeOwnRefused is why the account Claude Code itself is signed in to,
// user, can't be used: Anthropic refused the credential Claude Code holds
// for it now; "" when it didn't.
func claudeOwnRefused(user string) string {
	c, _, ok := claudeCredential()
	if !ok {
		return ""
	}
	loginsMu.Lock()
	ls := readLogins()
	loginsMu.Unlock()
	return claudeRefusedOf(ls, user, c.version())
}

// claudeOwnRefusedIn is claudeOwnRefused with the saved logins read
// already.
func claudeOwnRefusedIn(ls []savedLogin, user string) string {
	c, _, ok := claudeCredential()
	if !ok {
		return ""
	}
	return claudeRefusedOf(ls, user, c.version())
}

// claudeRefusedOf is why the saved Claude account user can't be used on
// the credential version v: Anthropic refused that one; "" when it didn't.
func claudeRefusedOf(ls []savedLogin, user, v string) string {
	for _, l := range ls {
		if l.Agent == "claude" && strings.EqualFold(l.User, user) && l.Refused == v && l.Lapsed != "" {
			return l.Lapsed
		}
	}
	return ""
}
