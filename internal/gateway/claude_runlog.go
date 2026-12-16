package gateway

// What app.log says of a Claude Code run (T-388): one line as it starts,
// naming the account it is for, where it runs (a container's name, or this
// machine), the way out it is given (its proxy with no login, or direct)
// and the Claude Code it starts (its path and version). The three kinds of
// run write it: a turn's run (startRun), a one-off (askClaude, askClaudeTUI)
// and a /usage read (claudeUsage). A value that can't be read is unknown,
// and a proxy that still looks like it holds a credential is unknown too.
// The lapse's `claude auth status` ask is not one of these runs: its own
// line is logClaudeLapseFacts'.

import (
	"context"
	"log"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/claudecode"
	"github.com/yetone/magpie/internal/netproxy"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/redact"
)

// logClaudeRun writes one line for a Claude Code run that has started: kind
// is what the run is (turn, test, usage), account the Claude account it is
// for ("" when nobody named one), binary the Claude Code it runs, and env
// the environment it is given before the proxy goes in, which says the
// proxy it goes through as the run's own does (netproxy.EnvSaid).
func logClaudeRun(ctx context.Context, kind, account string, binary claudeCLI, env []string) {
	if account == "" {
		account = provider.ClaudeAccountInCtx(ctx)
	}
	who := "unknown"
	if account != "" {
		who = provider.LogName(logSafe(account))
	}
	where := "host"
	if binary.ctr != nil {
		where = "container:unknown"
		if name := strings.TrimSpace(binary.ctr.Name); name != "" {
			where = "container:" + logSafe(name)
		}
	}
	path := binary.path
	if path == "" && binary.wsl != nil {
		path = binary.wsl.Path
	}
	shown := "unknown"
	if path != "" {
		shown = provider.LogName(logSafe(path))
	}
	version := "unknown"
	if v := claudeRunVersion(binary); v != "" {
		version = logSafe(v)
	}
	log.Printf("claude: run kind=%s account=%s where=%s proxy=%s claude=%s version=%s",
		kind, who, where, claudeRunProxy(claudeProxy(ctx), env), shown, version)
}

// claudeRunProxy is the way out a Claude Code run is given, as the log
// says it: the proxy's address with no login or password, "direct" when it
// goes straight out, "unknown" when it can't be read. Anything still shaped
// like a credential (a login, a query, a value the scrub mask finds) is
// left out whole.
func claudeRunProxy(choice string, env []string) string {
	addr, source := netproxy.EnvSaid(choice, env)
	switch source {
	case "direct", "none":
		return "direct"
	case "gone", "taken back":
		// a saved proxy that isn't there any more, or an area's IP taken
		// back: the run is sent to DeadProxy, which says nothing of the
		// proxy it was meant to use
		return "unknown"
	}
	addr = strings.TrimSpace(addr)
	if addr == "" || source == "invalid" {
		return "unknown"
	}
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") || strings.Contains(addr, "@") {
		return "unknown"
	}
	if redact.Scrub(addr) != addr {
		return "unknown"
	}
	return logSafe(addr)
}

// claudeRunVersion is the version of the Claude Code a run starts: read
// where it is installed, nothing run (claudecode.VersionRead), or, in a
// container, from the build its path names (<tools>/claude/<version>/claude).
// "" when it can't be read.
func claudeRunVersion(binary claudeCLI) string {
	if binary.ctr != nil {
		// <tools>/claude/<version>/claude: the build the container runs
		if v := filepath.Base(filepath.Dir(binary.path)); claudeVersionSegment(v) {
			return v
		}
		return ""
	}
	path := binary.path
	if path == "" && binary.wsl != nil {
		path = binary.wsl.Path
	}
	return claudecode.VersionRead(path)
}

// claudeVersionSegment is whether s is a Claude Code version as a tools
// folder names it: digits.digits.digits, optionally with a -suffix
// (claudectr's versionName lets a name like 2.1.337-rc).
func claudeVersionSegment(s string) bool {
	if i := strings.IndexByte(s, '-'); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

// claudeRunAccount is the account a run is for: the owner's (a turn), else
// the one a provider callback named in ctx, else the saved account whose
// config directory it is.
func claudeRunAccount(ctx context.Context, configDir, owner string) string {
	if user, _ := ownerAccount(owner); user != "" {
		return user
	}
	if user := provider.ClaudeAccountInCtx(ctx); user != "" {
		return user
	}
	return provider.ClaudeAccountInDir(configDir)
}
