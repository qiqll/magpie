package provider

// What a Claude account's sign-in and switches say in app.log (T-388): a
// sign-in says where the account lands (in its own container or on this
// machine), and a switch says the account it was on and the one it moved
// to. A Claude Code run's own line (the gateway's logClaudeRun) names the
// account through ClaudeAccountInCtx or ClaudeAccountInDir.

import (
	"context"
	"log"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/claudectr"
	"github.com/yetone/magpie/internal/redact"
)

// claudeAccountKey carries the name of the Claude account a Claude Code
// run is for through the callbacks the gateway runs Claude Code for (a
// warm-up, a model test, a /usage read), whose arguments hold only the
// account's config directory.
type claudeAccountKey struct{}

// withClaudeAccount is ctx carrying user, the Claude account a run is for.
func withClaudeAccount(ctx context.Context, user string) context.Context {
	if user == "" {
		return ctx
	}
	return context.WithValue(ctx, claudeAccountKey{}, user)
}

// ClaudeAccountInCtx is the Claude account a provider callback's run is
// for, "" when ctx names none.
func ClaudeAccountInCtx(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	user, _ := ctx.Value(claudeAccountKey{}).(string)
	return user
}

// ClaudeAccountInDir names the saved Claude account whose config directory
// is dir (claudeAccountDir), "" when none is: a directory no saved account
// has (Claude Code's own is named through the context, or the account a
// run is on). An accounts file that can't be read names none.
func ClaudeAccountInDir(dir string) string {
	if dir == "" {
		return ""
	}
	dir = filepath.Clean(dir)
	for _, l := range readLogins() {
		if l.Agent == "claude" && filepath.Clean(claudeAccountDir(l.User)) == dir {
			return l.User
		}
	}
	return ""
}

// logClaudeAccount is an account name as the log has it: secrets masked
// (redact.Scrub) and logName's quoting, so a name read from a vendor or a
// file can't carry a token or start a line of its own.
func logClaudeAccount(user string) string {
	return logName(redact.Scrub(user))
}

// logClaudeSignIn says where the Claude account user that was just added
// runs: in its own container here (named), on this machine, or unknown
// when claude-containers.json can't be read.
func logClaudeSignIn(user string) {
	where := "host"
	on, err := claudeCtrFor(user)
	switch {
	case err != nil:
		where = "unknown"
	case on:
		where = "container:" + claudectr.Prefix() + claudectr.AccountKey(user)
	}
	log.Printf("claude: sign-in account=%s where=%s", logClaudeAccount(user), where)
}

// logClaudeSwitch says the Claude account magpie switched from and to; no
// line when there was no account before or it is the one already on.
func logClaudeSwitch(from, to string) {
	if from == "" || to == "" || strings.EqualFold(from, to) {
		return
	}
	log.Printf("claude: switch account from=%s to=%s", logClaudeAccount(from), logClaudeAccount(to))
}
