package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/appdir"
)

// T-362: an account's plan type is the user's to set, in providers.json
// beside its name: the binding policy binds accounts by it, and the
// agent's own sign-in is never written. Unset, the account follows the
// plan its agent says.
func TestAccountPlanOfTheUsersOwn(t *testing.T) {
	home := signIn(t)
	codexSignIn(t, home, "new@example.com", "r-new")
	auth := filepath.Join(home, ".codex", "auth.json")
	was, err := os.ReadFile(auth)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := Find("codex"); err != nil || p.AccountPlan("new@example.com") != "" || p.PlanOf(p.Account) == "" {
		t.Fatalf("before any is set: %v %q %q", err, p.AccountPlan("new@example.com"), p.PlanOf(p.Account))
	}
	// said as the user typed it, its spaces run together
	if err := SetAccountPlan("codex", "NEW@example.com", "  Pro   Team "); err != nil {
		t.Fatal(err)
	}
	p, err := Find("codex")
	if err != nil {
		t.Fatal(err)
	}
	if got := p.AccountPlan("new@example.com"); got != "Pro Team" {
		t.Fatalf("plan %q", got)
	}
	// the account binds by the user's plan, not its agent's
	if got := p.PlanOf(p.Account); got != "Pro Team" {
		t.Fatalf("bound by %q", got)
	}
	// another account of the provider is its own
	if got := p.AccountPlan("somebody@example.com"); got != "" {
		t.Fatalf("another account's plan %q", got)
	}
	// kept in providers.json, never in the agent's sign-in
	got, err := os.ReadFile(auth)
	if err != nil || string(got) != string(was) {
		t.Fatalf("setting a plan wrote to the agent's sign-in: %v", err)
	}
	if s, _ := storedPicks("codex"); s.AccountPlans["new@example.com"] != "Pro Team" {
		t.Fatalf("providers.json holds %v", s.AccountPlans)
	}
	// control and format characters are kept out, and a plan too long is
	// refused
	if err := SetAccountPlan("codex", "new@example.com", "Pro‮\u0007Team"); err != nil {
		t.Fatal(err)
	}
	if got := AccountPlanOf("codex", "new@example.com"); got != "Pro Team" {
		t.Fatalf("plan %q", got)
	}
	if err := SetAccountPlan("codex", "new@example.com", strings.Repeat("p", MaxAccountPlan+1)); err == nil {
		t.Fatal("a plan too long was taken")
	}
	if err := SetAccountPlan("codex", "nobody@example.com", "pro"); err == nil {
		t.Fatal("a plan for an account there isn't was taken")
	}
	// taken off, the account follows its agent's again
	if err := SetAccountPlan("codex", "new@example.com", ""); err != nil {
		t.Fatal(err)
	}
	if p, _ := Find("codex"); p.AccountPlan("new@example.com") != "" {
		t.Fatal("the plan wasn't taken off")
	}
	// an account renamed takes its plan with it
	if err := SetAccountPlan("codex", "new@example.com", "Max"); err != nil {
		t.Fatal(err)
	}
	if err := moveAccountSettings("codex", map[string]string{"new@example.com": "renamed@example.com"}); err != nil {
		t.Fatal(err)
	}
	if got := AccountPlanOf("codex", "renamed@example.com"); got != "Max" {
		t.Fatalf("a renamed account's plan %q", got)
	}
	if _, err := os.Stat(filepath.Join(appdir.Config(), "providers.json")); err != nil {
		t.Fatal(err)
	}
}

// PlanOf of an account no user set is its agent's plan, and of none at all
// is none.
func TestPlanOfFallsBackToTheAgents(t *testing.T) {
	p := Provider{ID: "codex"}
	if got := p.PlanOf(&Account{User: "a@example.com", Plan: "plus"}); got != "plus" {
		t.Fatalf("plan %q", got)
	}
	p.AccountPlans = map[string]string{"a@example.com": "team"}
	if got := p.PlanOf(&Account{User: "a@example.com", Plan: "plus"}); got != "team" {
		t.Fatalf("the user's plan %q", got)
	}
	if got := p.PlanOf(nil); got != "" {
		t.Fatalf("no account is plan %q", got)
	}
}
