package provider

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// `magpie claude-ctr` finds an account by what magpie saved it as: its whole
// name, the email a Team or Enterprise seat alone is named by, and a
// setup-token account's name, which is no email at all (T-384). An account
// of its own beside a seat of its email is the one its own name names; the
// seats of an email are the answer only when it is named by its email alone.
func TestClaudeAccountsNamed(t *testing.T) {
	claudeHome(t)
	const tok = "Claude setup-token 0123456789abcdef"
	path := loginsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`[
  {"agent": "claude", "user": "me@x.io", "seen": "2026-12-16T10:00:00Z"},
  {"agent": "claude", "user": "me@x.io · Acme", "seen": "2026-12-16T10:00:00Z"},
  {"agent": "claude", "user": "`+tok+`", "seen": "2026-12-16T10:00:00Z", "auth": {"setupToken": "sk-ant-oat01-x"}},
  {"agent": "claude", "user": "team@x.io · Beta", "seen": "2026-12-16T10:00:00Z"},
  {"agent": "claude", "user": "team@x.io · Gamma", "seen": "2026-12-16T10:00:00Z"},
  {"agent": "codex", "user": "other@x.io", "seen": "2026-12-16T10:00:00Z"}
]`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		word string
		want []string
	}{
		{tok, []string{tok}}, // no email, and found all the same
		{"ME@X.IO", []string{"me@x.io"}},
		{"me@x.io · acme", []string{"me@x.io · Acme"}},
		// a seat's whole name never names the personal account of its email,
		// nor a seat that isn't saved
		{"me@x.io · Nope", nil},
		{"team@x.io", []string{"team@x.io · Beta", "team@x.io · Gamma"}},
		{"team@x.io · beta", []string{"team@x.io · Beta"}},
		{"other@x.io", nil}, // another agent's account is no Claude account
		{"nobody@x.io", nil},
		{"", nil},
	} {
		got, known := ClaudeAccountsNamed(tc.word)
		if !reflect.DeepEqual(got, tc.want) || !known {
			t.Errorf("%q: %q, known %v; want %q", tc.word, got, known, tc.want)
		}
	}
}
