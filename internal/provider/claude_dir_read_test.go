package provider

// T-386: a saved Claude account's folder is read inside it, never through
// a link (a container account's Claude Code may have put one there), the
// last good read kept while it can't be; and the host writes nothing in
// the folder of an account that runs in a container.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// outsideFile writes b to a file outside every saved account's folder, as
// a host file a link could name, and gives its path.
func outsideFile(t *testing.T, home, name string, b []byte) string {
	t.Helper()
	p := filepath.Join(home, name)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func linkTo(t *testing.T, target, at string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(at)
	if err := os.Symlink(target, at); err != nil {
		t.Skipf("no links here: %v", err)
	}
}

const t386Creds = `{"claudeAiOauth":{"accessToken":"sk-ant-oat01-host","refreshToken":"sk-ant-ort01-host","expiresAt":4102444800000,"subscriptionType":"max"}}`

// A sign-in file that is a link, to a file of this machine's, is not read:
// unknown, the last good read kept.
func TestClaudeDirSignInThroughALinkNotRead(t *testing.T) {
	home := claudeHome(t)
	dir := claudeAccountDir("linked@example.com")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	host := outsideFile(t, home, "host-creds.json", []byte(t386Creds))
	linkTo(t, host, filepath.Join(dir, ".credentials.json"))
	if c, ok := readClaudeDir(dir); ok || c.OAuth.AccessToken != "" {
		t.Fatalf("the sign-in a link names was read: %+v", c.OAuth)
	}

	// a good read, then the file swapped for a link: what it said last
	good := `{"claudeAiOauth":{"accessToken":"sk-ant-oat01-own","refreshToken":"sk-ant-ort01-own","expiresAt":4102444800000}}`
	_ = os.Remove(filepath.Join(dir, ".credentials.json"))
	if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, ok := readClaudeDir(dir); !ok || c.OAuth.AccessToken != "sk-ant-oat01-own" {
		t.Fatalf("own sign-in = %+v %v", c.OAuth, ok)
	}
	linkTo(t, host, filepath.Join(dir, ".credentials.json"))
	if c, ok := readClaudeDir(dir); !ok || c.OAuth.AccessToken != "sk-ant-oat01-own" {
		t.Fatalf("after the swap = %+v %v, want the last good read", c.OAuth, ok)
	}
	// gone is gone
	_ = os.Remove(filepath.Join(dir, ".credentials.json"))
	if _, ok := readClaudeDir(dir); ok {
		t.Fatal("a sign-in gone still read")
	}
}

// The profile's plan, its models and its catalog are not read through a
// link, of the file's own name or of a folder on the way to it.
func TestClaudeDirProfileThroughALinkNotRead(t *testing.T) {
	home := claudeHome(t)
	dir := claudeAccountDir("profile@example.com")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	profile, _ := json.Marshal(map[string]any{
		"oauthAccount":                     map[string]any{"emailAddress": "profile@example.com", "accountUuid": "acct-h", "organizationUuid": "org-h", "billingType": "stripe_subscription", "organizationRateLimitTier": "default_claude_max_20x", "planDisplayName": "Host Max"},
		"additionalModelOptionsCache":      []map[string]any{{"value": "claude-host-only-1", "label": "Host only"}},
		"additionalModelOptionsAnsweredAt": 1,
	})
	host := outsideFile(t, home, "host-profile.json", profile)
	linkTo(t, host, filepath.Join(dir, ".claude.json"))

	if s := claudeDirShownPlan(dir); s != "" {
		t.Errorf("the plan a link's file names was read: %q", s)
	}
	if m, ok := readClaudeCodeModels(filepath.Join(dir, ".claude.json")); ok {
		t.Errorf("the models a link's file names were read: %+v", m.extra)
	}

	// a folder on the way that is a link, leading out of the account's
	hostCache := filepath.Join(home, "host-cache")
	if err := os.MkdirAll(filepath.Join(hostCache, "model-catalog"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostCache, "model-catalog", claudeCatalogName("org-h", "acct-h")), []byte(`{"version":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	linkTo(t, hostCache, filepath.Join(dir, "cache"))
	if _, err := readClaudeState(filepath.Join(dir, "cache", "model-catalog", claudeCatalogName("org-h", "acct-h"))); err == nil {
		t.Error("a file was read through a folder linked out of the account's")
	}

	// the same files of its own are read
	_ = os.Remove(filepath.Join(dir, ".claude.json"))
	if err := os.WriteFile(filepath.Join(dir, ".claude.json"), profile, 0o600); err != nil {
		t.Fatal(err)
	}
	if m, ok := readClaudeCodeModels(filepath.Join(dir, ".claude.json")); !ok || !slices.ContainsFunc(m.extra, func(x claudeExtra) bool { return x.id == "claude-host-only-1" }) {
		t.Errorf("its own models = %+v %v", m.extra, ok)
	}
	// and kept when it turns into a link
	linkTo(t, host, filepath.Join(dir, ".claude.json"))
	if m, ok := readClaudeCodeModels(filepath.Join(dir, ".claude.json")); !ok || !slices.ContainsFunc(m.extra, func(x claudeExtra) bool { return x.id == "claude-host-only-1" }) {
		t.Errorf("after the swap = %+v %v, want the last good read", m.extra, ok)
	}
}

// A saved account's .claude.json that is a link is left as it is: the
// onboarding and trust marks never write the file it names.
func TestClaudeMarksNeverThroughALink(t *testing.T) {
	home := claudeHome(t)
	dir := claudeAccountDir("marks@example.com")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	was := []byte(`{"secret": "the host's own"}` + "\n")
	host := outsideFile(t, home, "host-state.json", was)
	linkTo(t, host, filepath.Join(dir, ".claude.json"))

	claudeOnboarded(dir, nil)
	if err := ClaudeTrustFolder(dir, "/tmp/magpie-claude-work-501"); err == nil {
		t.Error("ClaudeTrustFolder wrote through a link")
	}
	if b, _ := os.ReadFile(host); string(b) != string(was) {
		t.Fatalf("the file a link names was written: %s", b)
	}
	if fi, err := os.Lstat(filepath.Join(dir, ".claude.json")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link was replaced: %v", err)
	}
}

// An account that runs in its container has nothing written in its folder
// by this machine: no onboarding mark, no trusted folder (its container
// writes them, the gateway's ctrMarkFor). One that runs here is marked as
// before.
func TestClaudeMarksLeaveAContainerAccount(t *testing.T) {
	claudeHome(t)
	ctrContainers(t, `{"enabled": true, "accounts": {"boxed@example.com": {"enabled": true}}}`)
	boxed := claudeAccountDir("boxed@example.com")
	here := claudeAccountDir("here@example.com")
	for _, d := range []string{boxed, here} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const key = "/tmp/magpie-claude-work-501"

	claudeOnboarded(boxed, map[string]any{"emailAddress": "boxed@example.com"})
	if err := ClaudeTrustFolder(boxed, key); !errors.Is(err, ErrClaudeDirInCtr) {
		t.Errorf("ClaudeTrustFolder = %v, want ErrClaudeDirInCtr", err)
	}
	if _, err := os.Lstat(filepath.Join(boxed, ".claude.json")); !os.IsNotExist(err) {
		t.Fatalf("this machine wrote a container account's .claude.json (%v)", err)
	}
	// one there already is left as it was
	old := []byte(`{"numStartups": 2}` + "\n")
	if err := os.WriteFile(filepath.Join(boxed, ".claude.json"), old, 0o600); err != nil {
		t.Fatal(err)
	}
	claudeOnboarded(boxed, nil)
	_ = ClaudeTrustFolder(boxed, key)
	if b, _ := os.ReadFile(filepath.Join(boxed, ".claude.json")); string(b) != string(old) {
		t.Fatalf("a container account's .claude.json changed: %s", b)
	}

	claudeOnboarded(here, nil)
	if err := ClaudeTrustFolder(here, key); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(here, ".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil || m["hasCompletedOnboarding"] != true || m["projects"].(map[string]any)[key] == nil {
		t.Fatalf("an account that runs here isn't marked: %s", b)
	}
}

// A claude-containers.json that can't be read leaves where an account
// runs unknown: nothing is written in its folder.
func TestClaudeMarksLeaveAnUnknownAccount(t *testing.T) {
	claudeHome(t)
	ctrContainers(t, `{"enabled": tru`)
	dir := claudeAccountDir("unknown@example.com")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	claudeOnboarded(dir, nil)
	if err := ClaudeTrustFolder(dir, "/tmp/x"); !errors.Is(err, ErrClaudeDirInCtr) {
		t.Errorf("ClaudeTrustFolder = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, ".claude.json")); !os.IsNotExist(err) {
		t.Fatalf("written (%v)", err)
	}
}

// A file magpie writes in a saved account's folder is made inside it and
// renamed over the name: a link there, of the file's own name or of a
// folder on the way, never has the bytes written where it leads.
func TestClaudeAccountFileWrittenNeverThroughALink(t *testing.T) {
	home := claudeHome(t)
	dir := claudeAccountDir("write@example.com")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	was := []byte("the host's own\n")
	host := outsideFile(t, home, "host-rc", was)
	linkTo(t, host, filepath.Join(dir, ".credentials.json"))
	if err := WriteClaudeAccountFile(filepath.Join(dir, ".credentials.json"), []byte(t386Creds)); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(host); string(b) != string(was) {
		t.Fatalf("written through the link: %s", b)
	}
	if fi, err := os.Lstat(filepath.Join(dir, ".credentials.json")); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		t.Fatalf("not a file of its own: %v %v", fi, err)
	}

	outside := filepath.Join(home, "outside-projects")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	linkTo(t, outside, filepath.Join(dir, "projects"))
	if err := WriteClaudeAccountFile(filepath.Join(dir, "projects", "-w", "s.jsonl"), []byte("{}\n")); err == nil {
		t.Error("written through a folder linked out of the account's")
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Fatalf("written outside: %v", ents)
	}
}
