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
	f := file{FirstUsedRead: true, Providers: []Provider{{ID: "codex", // served through the gateway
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
		if got := AccountWarming("codex", c.user, now, c.warmup); got != c.want {
			t.Errorf("%s at %v: %v, want %v", c.user, c.warmup, got, c.want)
		}
	}
}

// An account the gateway doesn't serve (Codex set to switch its sign-in
// only) counts from the day it was added, as growth's countIn does, never
// warming for good for a first use magpie can't see (T-354 review L2).
func TestAccountWarmingOfAnAccountTheGatewayDoesntServe(t *testing.T) {
	sandboxHome(t)
	now := time.Now().UTC().Truncate(time.Second)
	f := file{FirstUsedRead: true, Providers: []Provider{{ID: "codex", SwitchOnly: true,
		AccountAdded: map[string]time.Time{"old@x.io": now.Add(-48 * time.Hour), "new@x.io": now.Add(-time.Hour)},
	}}}
	if err := store(f); err != nil {
		t.Fatal(err)
	}
	if AccountWarming("codex", "old@x.io", now, 24*time.Hour) {
		t.Fatal("an account added two days ago is still warming")
	}
	if !AccountWarming("codex", "new@x.io", now, 24*time.Hour) {
		t.Fatal("an account added an hour ago has warmed")
	}
}
