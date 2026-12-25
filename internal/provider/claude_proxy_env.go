package provider

// Claude Code on its own subscription asks Anthropic itself, as the account
// it is signed in to, through the proxy its env names. An account's own
// proxy (AccountProxies) was only ever honoured on what the gateway sends,
// so a switch of the sign-in, by magpie (SwitchWhenSpent) or by the user,
// left every account on one route (#1807, kensenzhao). So while the Claude
// subscription has a proxy for any of its accounts, the env of Claude
// Code's settings.json names the proxy of the account it is signed in to:
// that account's own, else the subscription's (ProxyOfLogin), none for
// "direct". Claude Code reads its env as it starts, so it is the sessions
// started after a switch that go the new account's way, as with the
// sign-in itself.
//
// A proxy the user set in that env is theirs: magpie writes none beside
// it. magpie keeps the values it wrote (claude-proxy-env.json), and a key
// counts as its own only while it still holds that value; it takes out
// only those.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/yetone/magpie/internal/settings"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/tidwall/gjson"
	"github.com/tidwall/jsonc"
	"github.com/yetone/magpie/internal/appdir"
	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/netproxy"
)

// claudeProxyAddr are the keys Claude Code takes its proxy from (Node's
// and Bun's, each in both cases); one the user set says the route is
// theirs.
var claudeProxyAddr = []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"}

// claudeProxyWrites are the keys magpie writes the account's proxy to.
var claudeProxyWrites = []string{"HTTPS_PROXY", "HTTP_PROXY"}

// claudeNoProxy keeps loopback off the proxy: magpie's gateway, and an
// MCP server on this machine, are reached straight.
const claudeNoProxy = "localhost,127.0.0.1,::1"

var claudeProxyEnvMu sync.Mutex

func claudeProxyRecordPath() string {
	return filepath.Join(filepath.Dir(Path()), "claude-proxy-env.json")
}

func claudeSettingsFile() string { return filepath.Join(appdir.ClaudeDir(), "settings.json") }

// readClaudeProxyRecord is what magpie last wrote to Claude Code's env, by
// key. One that can't be read is an error, never "nothing written": that
// would make magpie's own values look like the user's for good.
func readClaudeProxyRecord() (map[string]string, error) {
	m := map[string]string{}
	b, err := os.ReadFile(claudeProxyRecordPath())
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", claudeProxyRecordPath(), err)
	}
	return m, nil
}

func writeClaudeProxyRecord(m map[string]string) error {
	if len(m) == 0 {
		if err := os.Remove(claudeProxyRecordPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(claudeProxyRecordPath(), append(b, '\n'))
}

// claudeAccountProxy is the proxy Claude Code signed in to user should go
// through, as an address its env takes; "" for none of magpie's. It is
// the account's own, else the subscription's (ProxyOfLogin), while either
// names one; none and "direct" write nothing. A SOCKS proxy is one Claude
// Code can't use, and the loopback bridge that could carry it lives only
// while magpie runs, while this env outlives it: it goes nowhere
// (DeadProxy), as does one that can't be read or an area's proxy that
// isn't at a public address any more. Never direct.
func claudeAccountProxy(user string) string {
	s, ok := storedPicks("claude")
	if !ok || user == "" || s.Proxy == "" && len(s.AccountProxies) == 0 {
		return ""
	}
	v := strings.TrimSpace(ProxyOfLogin("claude", user))
	if v == "" || strings.EqualFold(v, "direct") {
		return ""
	}
	if p := netproxy.PinChoice(v); p == netproxy.RefusedProxy {
		log.Printf("claude: %s's proxy %s isn't at a public address any more; Claude Code is sent nowhere", user, netproxy.Redact(v))
		return netproxy.DeadProxy
	} else if p != v {
		// an area's proxy, at the address checked public when this ran
		v = p
	}
	u, err := netproxy.Parse(v)
	if err != nil && (settings.IsProxyRef(v) || v == netproxy.IPTakenBack) {
		// a saved proxy that is gone, or an area's IP taken back: sessions
		// fail, they don't leave direct
		return netproxy.DeadProxy
	}
	if err != nil || u.Host == "" {
		log.Printf("claude: %s's proxy %s can't be read; Claude Code is sent nowhere", user, netproxy.Redact(v))
		return netproxy.DeadProxy
	}
	if netproxy.IsSOCKS(u) {
		// Claude Code takes only http:// and https:// proxies (#2651), and
		// magpie's bridge to a SOCKS one is on this process's loopback:
		// gone the moment magpie quits, while this env stays. Nowhere, then,
		// never direct
		log.Printf("claude: %s's proxy %s is SOCKS, which Claude Code can't use; its sessions go nowhere (set an HTTP proxy for this account)", user, netproxy.Redact(v))
		return netproxy.DeadProxy
	}
	return u.String()
}

// SyncClaudeProxyEnv has the env of Claude Code's settings.json name the
// proxy of the account user, the one it is signed in to (see the top of
// this file), and answers the proxy written, "" when none of magpie's is
// there now.
func SyncClaudeProxyEnv(user string) (string, error) {
	return setClaudeProxyEnv(claudeAccountProxy(user))
}

func setClaudeProxyEnv(want string) (string, error) {
	claudeProxyEnvMu.Lock()
	defer claudeProxyEnvMu.Unlock()
	rec, err := readClaudeProxyRecord()
	if err != nil {
		return "", err
	}
	if want == "" && len(rec) == 0 {
		return "", nil // nothing of magpie's there, nor to be
	}
	path := claudeSettingsFile()
	raw, err := edit.Read(path)
	if err != nil {
		return "", err
	}
	env := map[string]gjson.Result{}
	if len(bytes.TrimSpace(raw)) > 0 {
		stripped := jsonc.ToJSON(raw)
		if !json.Valid(stripped) {
			return "", fmt.Errorf("%s can't be read; its proxy left as it is", path)
		}
		gjson.GetBytes(stripped, "env").ForEach(func(k, v gjson.Result) bool {
			env[k.String()] = v
			return true
		})
	}
	cur := func(k string) (string, bool) {
		v, ok := env[k]
		return v.String(), ok
	}
	ours := func(k string) bool {
		v, ok := cur(k)
		return ok && rec[k] != "" && v == rec[k]
	}
	userRoute := false
	for _, k := range claudeProxyAddr {
		if _, ok := cur(k); ok && !ours(k) {
			userRoute = true
		}
	}
	var del []string
	set := map[string]string{}
	if want == "" || userRoute {
		for k := range rec {
			if ours(k) {
				del = append(del, "env."+k)
			}
		}
		if userRoute && want != "" {
			log.Printf("claude: settings.json's env has a proxy of the user's own; magpie leaves it, and writes no account's proxy")
		}
		want = ""
	} else {
		for _, k := range claudeProxyWrites {
			set[k] = want
		}
		// one the user set, in either case, is theirs
		_, upper := cur("NO_PROXY")
		_, lower := cur("no_proxy")
		if ours("NO_PROXY") || !upper && !lower {
			set["NO_PROXY"] = claudeNoProxy
		}
	}
	// what is about to be written is kept first: a crash between the two
	// then leaves a record of a value that isn't there, never a value of
	// magpie's that looks like the user's
	changed := len(del) > 0
	for k, v := range set {
		if c, ok := cur(k); !ok || c != v {
			changed = true
		}
	}
	if len(set) > 0 {
		if err := writeClaudeProxyRecord(set); err != nil {
			return "", err
		}
	}
	if changed {
		var kvs []edit.KV
		for _, k := range append(claudeProxyWrites, "NO_PROXY") {
			if v, ok := set[k]; ok {
				kvs = append(kvs, edit.KV{Path: "env." + k, Value: v})
			}
		}
		if len(kvs) > 0 {
			if err := edit.SetJSON(path, kvs...); err != nil {
				return "", err
			}
		}
		if len(del) > 0 {
			if err := edit.DelJSON(path, del...); err != nil {
				return "", err
			}
		}
	}
	if len(set) == 0 {
		if err := writeClaudeProxyRecord(nil); err != nil {
			return "", err
		}
	}
	return want, nil
}

// syncClaudeProxyEnvNow is SyncClaudeProxyEnv for the account Claude Code
// is signed in to now, for a change the switch didn't make: the user's own
// sign-in in Claude Code, or a proxy picked in the editor.
func syncClaudeProxyEnvNow() {
	if s, _ := storedPicks("claude"); s.Proxy == "" && len(s.AccountProxies) == 0 {
		if rec, err := readClaudeProxyRecord(); err == nil && len(rec) == 0 {
			return // none to write, none written
		}
	}
	ls := Logins("claude")
	user := ""
	for _, l := range ls {
		if l.Active && user == "" || l.Uses {
			// the setup-token it uses over its sign-in, if any
			user = l.User
		}
	}
	if user == "" && (len(ls) > 0 || settings.AccountDiscoveryOff() || claudeKeychain) {
		// whose Claude Code is signed in to isn't known: a keychain read
		// refused, a credential being written, a stand-in account listed
		// while Claude Code is signed out, or discovery off. What magpie
		// wrote stays as it is: clearing it would send Claude Code direct.
		// A sign-in made later syncs at the next look.
		return
	}
	if _, err := SyncClaudeProxyEnv(user); err != nil {
		log.Printf("claude: writing the account's proxy to settings.json: %v", err)
	}
}

// ProxyEdited has Claude Code's env follow a saved proxy that was edited:
// its settings.json holds the address as a snapshot, so an account that
// chose the proxy by name needs it written again.
func ProxyEdited() { syncClaudeProxyEnvNow() }
