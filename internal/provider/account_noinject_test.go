package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The switch is kept per Codex account by its name in lower case, off left
// out of the file; a provider that isn't Codex's or an account it hasn't
// is refused; the accounts All gives carry it, and it moves with a rename.
func TestSetAccountNoInject(t *testing.T) {
	signIn(t) // me@example.com on codex
	if err := SetAccountNoInject("codex", "Me@Example.com", true); err != nil {
		t.Fatal(err)
	}
	p, err := Find("codex")
	if err != nil {
		t.Fatal(err)
	}
	if !p.AccountNoInject("ME@example.com") {
		t.Fatal("not set")
	}
	if !p.AccountNoInjects["me@example.com"] {
		t.Fatalf("kept as %v", p.AccountNoInjects)
	}
	carried := false
	for _, a := range All() {
		if a.ID == "codex" && a.Account != nil && strings.EqualFold(a.Account.User, "me@example.com") {
			carried = a.AccountNoInject(a.Account.User)
		}
	}
	if !carried {
		t.Fatal("the account All gives doesn't carry it")
	}
	if err := SetAccountNoInject("codex", "nobody@example.com", true); err == nil {
		t.Fatal("an account it hasn't was set")
	}
	if err := SetAccountNoInject("codex", "me@example.com", false); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(Path())
	if strings.Contains(string(b), "accountNoInject") {
		t.Fatalf("off was written: %s", b)
	}
	if err := Save(Provider{ID: "relay", Name: "Relay", Key: "k1", Chat: "http://127.0.0.1:1/v1"}); err != nil {
		t.Fatal(err)
	}
	if err := SetAccountNoInject("relay", "k1", true); err == nil {
		t.Fatal("a key provider's account was set")
	}
	if got := normalAccountNoInject(map[string]bool{" A@x ": true, "b": false, "": true}); len(got) != 1 || !got["a@x"] {
		t.Fatalf("normal %v", got)
	}
}

// An account renamed keeps the switch under its new name.
func TestAccountNoInjectMovesWithRename(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	isolate(t)
	if err := editStored("codex", func(q *Provider) bool {
		q.AccountNoInjects = map[string]bool{"old": true}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if err := moveAccountSettings("codex", map[string]string{"Old": "New"}); err != nil {
		t.Fatal(err)
	}
	f, err := read()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range f.Providers {
		if p.ID == "codex" {
			if !p.AccountNoInjects["new"] || p.AccountNoInjects["old"] {
				t.Fatalf("after the rename %v", p.AccountNoInjects)
			}
			return
		}
	}
	t.Fatal("codex not saved")
}

// A Codex account set not to inject is sent the client's instructions and
// input as they came: no Codex instructions are added and the client's own
// aren't moved into the input; everything else codexBody shapes stays (the
// stream flags and dropped sampling knobs). Without the switch the model's
// Codex instructions go first in the input, as before.
func TestCodexBodyNoInjectLeavesTheClientsInstructionsAlone(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(`{"models":[
	  {"slug":"gpt-6.2-sol","model_messages":{"instructions_template":"You are Codex, based on GPT-6.2.\nMore."}}]}`), 0o644)
	type body struct {
		Instructions *string          `json:"instructions"`
		Input        []map[string]any `json:"input"`
		Store        *bool            `json:"store"`
		Stream       *bool            `json:"stream"`
	}
	in := `{"model":"gpt-6.2-sol","instructions":"You are Pi.","max_output_tokens":10,"input":[{"type":"message","role":"user","content":"hi"}]}`
	var m body
	if err := json.Unmarshal(codexBodyNoInject([]byte(in)), &m); err != nil {
		t.Fatal(err)
	}
	if m.Instructions == nil || *m.Instructions != "You are Pi." {
		t.Fatalf("the client's instructions weren't kept as sent: %s", codexBodyNoInject([]byte(in)))
	}
	if len(m.Input) != 1 || m.Input[0]["role"] != "user" {
		t.Fatalf("input changed: %v", m.Input)
	}
	if m.Store == nil || *m.Store || m.Stream == nil || !*m.Stream {
		t.Fatalf("shaping stopped: %s", codexBodyNoInject([]byte(in)))
	}

	// no instructions from the client: none added, no developer item put in
	in = `{"model":"gpt-6.2-sol","input":[{"type":"message","role":"user","content":"hi"}]}`
	m = body{}
	if err := json.Unmarshal(codexBodyNoInject([]byte(in)), &m); err != nil {
		t.Fatal(err)
	}
	if m.Instructions != nil || len(m.Input) != 1 || m.Input[0]["role"] != "user" {
		t.Fatalf("instructions were added: %s", codexBodyNoInject([]byte(in)))
	}

	// with the switch off (as before), Codex's instructions go first as a developer item
	m = body{}
	if err := json.Unmarshal(codexBody([]byte(in)), &m); err != nil {
		t.Fatal(err)
	}
	if m.Instructions != nil || len(m.Input) != 2 || m.Input[0]["role"] != "developer" {
		t.Fatalf("instructions weren't added: %s", codexBody([]byte(in)))
	}
}

// Prepare reads the account's switch: on, the request goes without Codex's
// instructions; off, with them. The account's map and the stored one both
// count, as AccountCaps's do.
func TestPrepareLeavesCodexInstructionsOutForTheAccount(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(`{"models":[{"slug":"gpt-6.2-sol","model_messages":{"instructions_template":"You are Codex, based on GPT-6.2.\nMore."}}]}`), 0o644)
	in := `{"model":"gpt-6.2-sol","input":[{"type":"message","role":"user","content":"hi"}]}`
	acct := &Account{Agent: "codex", User: "a@example.com", body: codexBody}
	hasCodex := func(b []byte) bool { return strings.Contains(string(b), "based on GPT-6.2") }
	on := Provider{ID: "codex", Account: acct, AccountNoInjects: map[string]bool{"a@example.com": true}}
	if hasCodex(on.Prepare([]byte(in))) {
		t.Fatalf("no-inject account still got Codex's instructions: %s", on.Prepare([]byte(in)))
	}
	off := Provider{ID: "codex", Account: acct}
	if !hasCodex(off.Prepare([]byte(in))) {
		t.Fatalf("an account without the switch got none: %s", off.Prepare([]byte(in)))
	}
	// stored only (an account made afresh carries no map of its own)
	isolate(t)
	if err := editStored("codex", func(q *Provider) bool {
		q.AccountNoInjects = map[string]bool{"b@example.com": true}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	fresh := Provider{ID: "codex", Account: &Account{Agent: "codex", User: "B@Example.com", body: codexBody}}
	if hasCodex(fresh.Prepare([]byte(in))) {
		t.Fatalf("the stored switch wasn't read: %s", fresh.Prepare([]byte(in)))
	}
}

// A login renamed as logins.json is written (noteAdded) takes the switch
// to its new name, as it does its plan type; removing it under the new
// name drops it.
func TestAccountNoInjectMovesWithARenamedLogin(t *testing.T) {
	firstUsedFixture(t, time.Hour)
	if err := SetAccountNoInject("codex", "new@example.com", true); err != nil {
		t.Fatal(err)
	}
	noteAdded(nil, map[loginAccount]loginAccount{{"codex", "new@example.com"}: {"codex", "renamed@example.com"}}, nil)
	s, _ := storedPicks("codex")
	if !s.AccountNoInjects["renamed@example.com"] || s.AccountNoInjects["new@example.com"] || len(s.AccountNoInjects) != 1 {
		t.Fatalf("renamed: %v", s.AccountNoInjects)
	}
	forgetAdded("codex", "renamed@example.com")
	if s, _ := storedPicks("codex"); s.AccountNoInjects != nil {
		t.Fatalf("removed under its new name, kept %v", s.AccountNoInjects)
	}
}
