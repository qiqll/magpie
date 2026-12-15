package provider

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/renewal"
)

// T-363: a renewal the user recorded for an account — renewed, not
// renewed or expired, and when — is kept in providers.json, never in the
// agent's sign-in; it moves with a renamed account and goes when the
// account is removed.
func TestAccountRenewalKept(t *testing.T) {
	home := signIn(t)
	codexSignIn(t, home, "paid@example.com", "r-paid")
	auth := filepath.Join(home, ".codex", "auth.json")
	was, err := os.ReadFile(auth)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-2 * 24 * time.Hour).Truncate(time.Second)
	if err := SetAccountRenewal("codex", "PAID@example.com", renewal.Renewal{State: renewal.Renewed, At: at}); err != nil {
		t.Fatal(err)
	}
	got, ok := AccountRenewalOf("codex", "paid@example.com")
	if !ok || got.State != renewal.Renewed || !got.At.Equal(at) {
		t.Fatalf("kept %+v %v", got, ok)
	}
	if s, _ := storedPicks("codex"); s.AccountRenewals["paid@example.com"].State != renewal.Renewed {
		t.Fatalf("providers.json holds %v", s.AccountRenewals)
	}
	// the agent's own sign-in is never written to
	if now, err := os.ReadFile(auth); err != nil || string(now) != string(was) {
		t.Fatalf("setting a renewal wrote to the agent's sign-in: %v", err)
	}
	// the editor's Save of a form without it keeps it
	if p, err := Find("codex"); err != nil {
		t.Fatal(err)
	} else {
		q := *p
		q.AccountRenewals = nil
		if err := Save(q); err != nil {
			t.Fatal(err)
		}
		if got, ok := AccountRenewalOf("codex", "paid@example.com"); !ok || got.State != renewal.Renewed {
			t.Fatalf("the editor's Save dropped it: %+v %v", got, ok)
		}
	}
	// another account's is its own, and one there isn't is refused
	if _, ok := AccountRenewalOf("codex", "somebody@example.com"); ok {
		t.Fatal("another account has one")
	}
	if err := SetAccountRenewal("codex", "nobody@example.com", renewal.Renewal{State: renewal.Renewed}); err == nil {
		t.Fatal("a renewal for an account there isn't was taken")
	}
	// an account renamed takes its renewal with it
	if err := moveAccountSettings("codex", map[string]string{"paid@example.com": "renamed@example.com"}); err != nil {
		t.Fatal(err)
	}
	if s, _ := storedPicks("codex"); s.AccountRenewals["renamed@example.com"].State != renewal.Renewed || len(s.AccountRenewals) != 1 {
		t.Fatalf("after the rename: %v", s.AccountRenewals)
	}
	// taken off, nothing is kept
	if err := SetAccountRenewal("codex", "paid@example.com", renewal.Renewal{State: renewal.Expired}); err != nil {
		t.Fatal(err)
	}
	if err := SetAccountRenewal("codex", "paid@example.com", renewal.Renewal{}); err != nil {
		t.Fatal(err)
	}
	if s, _ := storedPicks("codex"); s.AccountRenewals["renamed@example.com"].State != renewal.Renewed || s.AccountRenewals["paid@example.com"].State != "" {
		t.Fatalf("taken off, kept %v", s.AccountRenewals)
	}
	// removed, its renewal goes with it
	forgetAdded("codex", "renamed@example.com")
	if s, _ := storedPicks("codex"); s.AccountRenewals["renamed@example.com"].State != "" {
		t.Fatalf("removed, its renewal stayed: %v", s.AccountRenewals)
	}
}

// A login renamed as logins.json is written (noteAdded) takes its renewal
// to its new name, as it does its start date (T-363).
func TestAccountRenewalMovesWithARenamedLogin(t *testing.T) {
	firstUsedFixture(t, time.Hour)
	if err := SetAccountRenewal("codex", "new@example.com", renewal.Renewal{State: renewal.Renewed}); err != nil {
		t.Fatal(err)
	}
	if err := SetAccountPlan("codex", "new@example.com", "Pro Team"); err != nil {
		t.Fatal(err)
	}
	noteAdded(nil, map[loginAccount]loginAccount{{"codex", "new@example.com"}: {"codex", "renamed@example.com"}}, nil)
	if s, _ := storedPicks("codex"); s.AccountRenewals["renamed@example.com"].State != renewal.Renewed || len(s.AccountRenewals) != 1 {
		t.Fatalf("renamed: %v", s.AccountRenewals)
	}
	// the plan type T-362 keeps goes with it too
	if s, _ := storedPicks("codex"); s.AccountPlans["renamed@example.com"] != "Pro Team" || len(s.AccountPlans) != 1 {
		t.Fatalf("renamed, the plan: %v", s.AccountPlans)
	}
	forgetAdded("codex", "renamed@example.com")
	if s, _ := storedPicks("codex"); s.AccountRenewals != nil {
		t.Fatalf("removed under its new name, kept %v", s.AccountRenewals)
	}
}

// A sync from a magpie that doesn't know the field (its record has none)
// keeps the renewals told here, of the accounts it has; a record with them
// brings its own, so one cleared there goes across (T-363).
func TestAccountRenewalSyncFromBefore(t *testing.T) {
	firstUsedFixture(t, time.Hour)
	ps, err := Stored()
	if err != nil {
		t.Fatal(err)
	}
	old := slices.Clone(ps) // the other computer's, from before T-363
	if err := SetAccountRenewal("codex", "new@example.com", renewal.Renewal{State: renewal.Unrenewed}); err != nil {
		t.Fatal(err)
	}
	if err := Mirror(old, nil); err != nil {
		t.Fatal(err)
	}
	if got, ok := AccountRenewalOf("codex", "new@example.com"); !ok || got.State != renewal.Unrenewed {
		t.Fatalf("a record with none took the renewal told here: %+v %v", got, ok)
	}

	came := slices.Clone(old)
	for i := range came {
		if came[i].ID == "codex" {
			came[i].AccountRenewals = map[string]renewal.Renewal{"new@example.com": {State: renewal.Expired}}
		}
	}
	if err := Mirror(came, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := AccountRenewalOf("codex", "new@example.com"); got.State != renewal.Expired {
		t.Fatalf("a record with one: %+v", got)
	}
}

// A renewal whose time a clock set back since puts out of bounds is kept,
// not dropped from the record by the next write.
func TestAccountRenewalKeptPastTheBound(t *testing.T) {
	firstUsedFixture(t, time.Hour)
	// written by hand, or by a magpie whose clock was right: past the
	// bound a clock set back since puts on it
	if err := editStored("codex", func(q *Provider) bool {
		q.AccountRenewals = map[string]renewal.Renewal{"new@example.com": {State: renewal.Renewed, At: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)}}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	p, err := Find("codex")
	if err != nil {
		t.Fatal(err)
	}
	q := *p
	q.AccountRenewals = nil
	if err := Save(q); err != nil {
		t.Fatal(err)
	}
	if s, _ := storedPicks("codex"); s.AccountRenewals["new@example.com"].State != renewal.Renewed {
		t.Fatalf("an unrelated write dropped it: %v", s.AccountRenewals)
	}
}

// A state magpie doesn't know, and a time before 2000 or more than ten
// years ahead, are refused: nothing is kept.
func TestAccountRenewalRefused(t *testing.T) {
	codexSignIn(t, signIn(t), "paid@example.com", "r-paid")
	set := func(r renewal.Renewal) error { return SetAccountRenewal("codex", "paid@example.com", r) }
	now := time.Now()
	for _, r := range []renewal.Renewal{
		{State: "paid"},
		{State: renewal.Renewed, At: time.Date(1999, 12, 31, 0, 0, 0, 0, time.UTC)},
		{State: renewal.Renewed, At: now.AddDate(11, 0, 0)},
	} {
		if err := set(r); err == nil {
			t.Errorf("%+v was taken", r)
		}
	}
	if s, _ := storedPicks("codex"); s.AccountRenewals != nil {
		t.Fatalf("refused, yet kept %v", s.AccountRenewals)
	}
	// a state alone, and a time alone, are both kept
	if err := set(renewal.Renewal{State: renewal.Unrenewed}); err != nil {
		t.Fatal(err)
	}
	if got, _ := AccountRenewalOf("codex", "paid@example.com"); got.State != renewal.Unrenewed || !got.At.IsZero() {
		t.Fatalf("state alone: %+v", got)
	}
	if err := set(renewal.Renewal{At: now.Truncate(time.Second)}); err != nil {
		t.Fatal(err)
	}
	if got, _ := AccountRenewalOf("codex", "paid@example.com"); got.State != "" || got.At.IsZero() {
		t.Fatalf("time alone: %+v", got)
	}
}
