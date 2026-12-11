package provider

import (
	"testing"
	"time"
)

// An account warms up for the warm-up after its first use through the
// gateway (T-354); one added and not used yet is warming once the ledger
// was read for first uses, and one whose age isn't known never is.
func TestAccountWarming(t *testing.T) {
	sandboxHome(t)
	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(-48 * time.Hour)
	f := file{FirstUsedRead: true, Providers: []Provider{{ID: "claude",
		AccountAdded:     map[string]time.Time{"new@x.io": now.Add(-time.Hour), "old@x.io": old, "unused@x.io": old},
		AccountFirstUsed: map[string]time.Time{"new@x.io": now.Add(-time.Hour), "old@x.io": old},
	}}}
	if err := store(f); err != nil {
		t.Fatal(err)
	}
	day := 24 * time.Hour
	for _, c := range []struct {
		user   string
		warmup time.Duration
		want   bool
	}{
		{"new@x.io", day, true},
		{"New@X.io", day, true}, // as the name is kept, in lower case
		{"old@x.io", day, false},
		{"unused@x.io", day, true},
		{"never@x.io", day, false}, // no day added: from before, never held
		{"new@x.io", 0, false},     // no warm-up set
	} {
		if got := AccountWarming("claude", c.user, now, c.warmup); got != c.want {
			t.Errorf("%s at %v: %v, want %v", c.user, c.warmup, got, c.want)
		}
	}
}
