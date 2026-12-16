package provider

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// `magpie claude-ctr` finds an account by what magpie saved it as: its whole
// name, the email a Team or Enterprise seat alone is named by, and a
// setup-token account's name, which is no email at all (T-384). A seat's
// whole name never names the personal account of its email: the seats are
// the answer only for a bare email.
func TestClaudeAccountsSaved(t *testing.T) {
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
		word  string
		name  string
		seats []string
	}{
		{tok, tok, nil}, // no email, and found all the same
		{"ME@X.IO", "me@x.io", nil},
		{"me@x.io · acme", "me@x.io · Acme", nil},
		// a seat's whole name never names the personal account of its
		// email, nor a seat that isn't saved
		{"me@x.io · Nope", "", nil},
		{"team@x.io", "", []string{"team@x.io · Beta", "team@x.io · Gamma"}},
		{"team@x.io · beta", "team@x.io · Beta", nil},
		{"other@x.io", "", nil}, // another agent's account is no Claude account
		{"nobody@x.io", "", nil},
		{"", "", nil},
	} {
		name, seats, known := ClaudeAccountsSaved(tc.word)
		if name != tc.name || !reflect.DeepEqual(seats, tc.seats) || !known {
			t.Errorf("%q: %q, seats %q, known %v; want %q, %q", tc.word, name, seats, known, tc.name, tc.seats)
		}
	}
}
