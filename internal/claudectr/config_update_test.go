package claudectr

// The file's accounts as `magpie claude-ctr` names them: an account by
// its whole name (a Team or Enterprise seat's "me@x.com · Acme"), or a
// seat by its email alone; and Update, the one change of the file under a
// lock (T-372).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Entry finds the account's own key, a seat by its email, and refuses an
// email two seats share.
func TestEntryNamesTheAccountItsEmailNames(t *testing.T) {
	c := Config{Accounts: map[string]Spec{
		"a@x.io":           {},
		"seat@x.io · Acme": {},
		"seat@x.io · Beta": {},
		"org@x.io · Acme":  {},
		"  Spaced@X.io  ":  {},
	}}
	for _, tc := range []struct {
		user, want string
		ok         bool
	}{
		{"a@x.io", "a@x.io", true},
		{" A@X.IO ", "a@x.io", true},
		{"org@x.io", "org@x.io · Acme", true},
		{"ORG@x.io · acme", "org@x.io · Acme", true},
		{"spaced@x.io", "  Spaced@X.io  ", true},
		{"seat@x.io", "", false}, // two seats of one email: which is meant is unknown
		{"nobody@x.io", "", false},
		{"", "", false},
	} {
		got, ok := c.Entry(tc.user)
		if got != tc.want || ok != tc.ok {
			t.Errorf("Entry(%q) = %q, %v; want %q, %v", tc.user, got, ok, tc.want, tc.ok)
		}
	}
}

// Update changes the file under its lock; a file that can't be read is an
// error, and nothing is written.
func TestUpdateChangesOrLeavesTheFile(t *testing.T) {
	const bad = `{"enabled": tru`
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(Path()) })
	if err := Update(func(c *Config) error { c.Enabled = true; return nil }); err == nil {
		t.Fatal("an unreadable file was written over")
	}
	if b, err := os.ReadFile(Path()); err != nil || string(b) != bad {
		t.Fatalf("the file changed: %q, %v", b, err)
	}
	if err := os.WriteFile(Path(), []byte(`{"enabled": false, "image": "kept:1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	on := true
	if err := Update(func(c *Config) error {
		c.Enabled = true
		c.Accounts = map[string]Spec{"a@x.io": {Enabled: &on}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, on := c.For("/x/" + AccountKey("a@x.io")); !c.Enabled || c.Image != "kept:1" || !on {
		t.Fatalf("Update lost the file's other settings: %+v", c)
	}
	if b, err := os.ReadFile(Path() + ".lock"); err != nil || len(b) != 0 {
		t.Fatalf("the lock file: %q, %v", b, err)
	}
}

// nothing holds the file open behind Update: it writes through a temp file
// of its own, gone with the save.
func TestSaveLeavesNoTempFile(t *testing.T) {
	dir := Path()
	t.Cleanup(func() { _ = os.Remove(dir) })
	if err := Save(Config{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(strings.TrimSuffix(dir, "/claude-containers.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".claude-containers-") {
			t.Errorf("a temp file was left: %s", e.Name())
		}
	}
}
