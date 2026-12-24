package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The two windows a Plus account is read with, and the weekly alone an
// idle account is read with before its next 5-hour window starts (the
// shape a plan with no 5-hour window sends too, the real Pro answer).
const (
	codexPlusBoth = `{"plan_type":"plus","rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":10,"limit_window_seconds":18000,"reset_after_seconds":3600},"secondary_window":{"used_percent":20,"limit_window_seconds":604800,"reset_after_seconds":86400}}}`
	codexPlusWeek = `{"plan_type":"plus","rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":20,"limit_window_seconds":604800,"reset_after_seconds":86400},"secondary_window":null}}`
	codexProBoth  = `{"plan_type":"pro","rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":10,"limit_window_seconds":18000,"reset_after_seconds":3600},"secondary_window":{"used_percent":20,"limit_window_seconds":604800,"reset_after_seconds":86400}}}`
	codexProWeek  = `{"plan_type":"pro","rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":20,"limit_window_seconds":604800,"reset_after_seconds":86400},"secondary_window":null}}`
)

// codexUnstartedFake serves /wham/usage with both while weekly is false,
// and with week alone once it is true.
func codexUnstartedFake(t *testing.T, both, week string, weekly *atomic.Bool) {
	t.Helper()
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backend-api/wham/usage" {
			w.WriteHeader(404)
			return
		}
		if weekly.Load() {
			io.WriteString(w, week)
			return
		}
		io.WriteString(w, both)
	}))
	t.Cleanup(fake.Close)
	old := CodexBase
	CodexBase = fake.URL + "/backend-api/codex"
	t.Cleanup(func() { CodexBase = old })
}

// resetCodexWindowCache forgets what an earlier test kept of the
// accounts' readings and quota history, so a new HOME reads afresh.
func resetCodexWindowCache(t *testing.T) {
	t.Helper()
	clear := func() {
		loginUsageCache.Lock()
		loginUsageCache.m, loginUsageCache.pending = nil, nil
		loginUsageCache.Unlock()
		lastQuotas.Lock()
		lastQuotas.m, lastQuotas.loaded = nil, false
		lastQuotas.Unlock()
		quotaHistMu.Lock()
		quotaHistOwn = quotaHistMine{}
		quotaHistMu.Unlock()
	}
	clear()
	t.Cleanup(clear)
}

func codexWindowNames(ws []QuotaWindow) string {
	names := make([]string, len(ws))
	for i, w := range ws {
		names[i] = w.Name
	}
	return strings.Join(names, ", ")
}

// codexCardFromUsage is the Usage page's card of me@example.com, read
// through fetchSubscriptionUsage (codexSubscriptionUsage).
func codexCardFromUsage(t *testing.T) SubscriptionQuota {
	t.Helper()
	for _, q := range fetchSubscriptionUsage(context.Background()) {
		if q.Provider == "codex" && strings.EqualFold(q.User, "me@example.com") {
			return q
		}
	}
	t.Fatal("no Codex card for me@example.com")
	return SubscriptionQuota{}
}

// An idle Plus account's /wham/usage answer has the weekly window alone,
// the next 5-hour window not started yet: the card shows the 5-hour
// window first, unused, once the account was read with one before.
func TestCodexUnstartedFiveHourWindowShown(t *testing.T) {
	signIn(t)
	resetCodexWindowCache(t)
	var weekly atomic.Bool
	codexUnstartedFake(t, codexPlusBoth, codexPlusWeek, &weekly)

	if q := codexCardFromUsage(t); codexWindowNames(q.Windows) != "5 hours, 7 days" {
		t.Fatalf("the account with both windows: %+v", q.Windows)
	}
	weekly.Store(true) // the 5-hour window ended, the next not started
	q := codexCardFromUsage(t)
	if got := codexWindowNames(q.Windows); got != "5 hours, 7 days" {
		t.Fatalf("windows %q, want the unstarted 5-hour one first and the week: %+v", got, q.Windows)
	}
	if w := q.Windows[0]; w.Used != 0 || w.ResetsAt != nil || w.Span != 5*time.Hour {
		t.Fatalf("the 5-hour window not started: %+v", w)
	}
	if w := q.Windows[1]; w.Used != 20 || w.Span != 7*24*time.Hour {
		t.Fatalf("the week as read: %+v", w)
	}
}

// The same reading on the LoginUsage path (the switch, routing and the
// Usage page's account cards).
func TestCodexLoginUsageShowsUnstartedFiveHourWindow(t *testing.T) {
	signIn(t)
	resetCodexWindowCache(t)
	var weekly atomic.Bool
	codexUnstartedFake(t, codexPlusBoth, codexPlusWeek, &weekly)

	read := func() SubscriptionQuota {
		t.Helper()
		resetLoginUsage(t) // a minute later: read again
		u := LoginUsage(context.Background(), "codex")
		q, ok := u["me@example.com"]
		if !ok {
			t.Fatalf("no me@example.com: %+v", u)
		}
		return q
	}
	if q := read(); codexWindowNames(q.Windows) != "5 hours, 7 days" {
		t.Fatalf("the account with both windows: %+v", q.Windows)
	}
	weekly.Store(true)
	q := read()
	if got := codexWindowNames(q.Windows); got != "5 hours, 7 days" {
		t.Fatalf("windows %q, want the unstarted 5-hour one first and the week: %+v", got, q.Windows)
	}
	if w := q.Windows[0]; w.Used != 0 || w.ResetsAt != nil || w.Span != 5*time.Hour {
		t.Fatalf("the 5-hour window not started: %+v", w)
	}
}

// A Pro plan has no 5-hour window: its weekly-only reading is left as
// read, even when the account's history has a 5-hour window.
func TestCodexNoFiveHourPlanStaysWeekly(t *testing.T) {
	signIn(t)
	resetCodexWindowCache(t)
	var weekly atomic.Bool
	codexUnstartedFake(t, codexProBoth, codexProWeek, &weekly)

	if q := codexCardFromUsage(t); codexWindowNames(q.Windows) != "5 hours, 7 days" {
		t.Fatalf("the account with both windows: %+v", q.Windows)
	}
	weekly.Store(true)
	q := codexCardFromUsage(t)
	if got := codexWindowNames(q.Windows); got != "7 days" {
		t.Fatalf("windows %q, want the week alone: %+v", got, q.Windows)
	}
}

// An account never read with a 5-hour window gets none made up: a
// weekly-only answer stays the week alone.
func TestCodexNeverSeenFiveHourStaysWeekly(t *testing.T) {
	signIn(t)
	resetCodexWindowCache(t)
	var weekly atomic.Bool
	weekly.Store(true)
	codexUnstartedFake(t, codexPlusBoth, codexPlusWeek, &weekly)

	q := codexCardFromUsage(t)
	if got := codexWindowNames(q.Windows); got != "7 days" {
		t.Fatalf("windows %q, want the week alone: %+v", got, q.Windows)
	}
}

// An account whose last reading on disk is already the week alone (the
// state a magpie upgraded to this fix starts in) still shows the 5-hour
// window when its quota history has one: the history is kept 45 days.
func TestCodexUnstartedFiveHourWindowFromHistory(t *testing.T) {
	signIn(t)
	resetCodexWindowCache(t)
	writeFile(t, quotaHistPath(), map[string]map[string][]QuotaPoint{
		"codex|me@example.com": {"5 hours": {{At: time.Now().Add(-time.Hour), Left: 80}}},
	})
	var weekly atomic.Bool
	weekly.Store(true)
	codexUnstartedFake(t, codexPlusBoth, codexPlusWeek, &weekly)

	q := codexCardFromUsage(t)
	if got := codexWindowNames(q.Windows); got != "5 hours, 7 days" {
		t.Fatalf("windows %q, want the unstarted 5-hour one from history and the week: %+v", got, q.Windows)
	}
	if w := q.Windows[0]; !w.Unstarted || w.Used != 0 || w.ResetsAt != nil {
		t.Fatalf("the 5-hour window not started: %+v", w)
	}
}

// Plans whose Codex allowance has only a weekly window stay weekly, with
// any case or spaces in plan_type.
func TestCodexWeeklyOnlyPlansStayWeekly(t *testing.T) {
	for _, plan := range []string{"pro", "promax", "prolite", "self_serve_business_prolite", " Pro "} {
		t.Run(plan, func(t *testing.T) {
			signIn(t)
			resetCodexWindowCache(t)
			var weekly atomic.Bool
			both := strings.Replace(codexPlusBoth, `"plan_type":"plus"`, `"plan_type":"`+plan+`"`, 1)
			week := strings.Replace(codexPlusWeek, `"plan_type":"plus"`, `"plan_type":"`+plan+`"`, 1)
			codexUnstartedFake(t, both, week, &weekly)

			if q := codexCardFromUsage(t); codexWindowNames(q.Windows) != "5 hours, 7 days" {
				t.Fatalf("the account with both windows: %+v", q.Windows)
			}
			weekly.Store(true)
			q := codexCardFromUsage(t)
			if got := codexWindowNames(q.Windows); got != "7 days" {
				t.Fatalf("windows %q, want the week alone: %+v", got, q.Windows)
			}
		})
	}
}

// The guards of codexShownWindows: no user, a weekly window whose length
// was not sent, credits carried onto the made-up window, and a made-up
// window never taken for one seen before or kept in quota history.
func TestCodexShownWindowsGuards(t *testing.T) {
	signIn(t)
	resetCodexWindowCache(t)
	seen := func(ws ...QuotaWindow) {
		loginUsageCache.Lock()
		loginUsageCache.m = map[string]loginUsageEntry{
			"codex/me@example.com": {q: SubscriptionQuota{Windows: ws}},
		}
		loginUsageCache.Unlock()
	}
	week := QuotaWindow{Name: "7 days", Span: week, Credits: true}
	seen(QuotaWindow{Name: "5 hours", Span: fiveHours, Used: 10})

	ws := codexShownWindows("me@example.com", "plus", []QuotaWindow{week})
	if len(ws) != 2 || ws[0].Name != "5 hours" || !ws[0].Unstarted || !ws[0].Credits || ws[0].Used != 0 || ws[0].ResetsAt != nil {
		t.Fatalf("the unstarted 5-hour window: %+v", ws)
	}
	// a weekly window whose length wasn't sent, named as a week
	if got := codexShownWindows("me@example.com", "plus", []QuotaWindow{{Name: "7 days"}}); len(got) != 2 || got[0].Name != "5 hours" {
		t.Fatalf("a week named 7 days: %+v", got)
	}
	// no user: nothing made up
	if got := codexShownWindows("", "plus", []QuotaWindow{week}); len(got) != 1 {
		t.Fatalf("no user: %+v", got)
	}
	// the made-up window is not one the vendor told
	five := ws[0]
	seen(five)
	if codexSeenFiveHour("me@example.com") {
		t.Fatal("a made-up 5-hour window counted as one seen before")
	}
	if _, ok := pointOf(five, time.Now(), time.Now()); ok {
		t.Fatal("quota history kept a point for a made-up 5-hour window")
	}
}

// The Codex warm-up sees the unstarted 5-hour window LoginUsage now
// carries, and a warm-up set to start the 5-hour windows starts it.
func TestCodexWarmStartsUnstartedFiveHourWindow(t *testing.T) {
	signIn(t)
	resetCodexWindowCache(t)
	var weekly atomic.Bool
	codexUnstartedFake(t, codexPlusBoth, codexPlusWeek, &weekly)
	if q := codexCardFromUsage(t); codexWindowNames(q.Windows) != "5 hours, 7 days" {
		t.Fatalf("the account with both windows: %+v", q.Windows)
	}
	weekly.Store(true)
	resetLoginUsage(t)

	var sent []string
	w := codexWarmer{path: filepath.Join(t.TempDir(), "codex-warmup.json"), now: time.Now,
		usage: codexWarmUsage,
		send: func(_ context.Context, user string) error {
			sent = append(sent, user)
			return nil
		}}
	rs := w.warmNow(context.Background(), "all", nil)
	if len(sent) != 1 || sent[0] != "me@example.com" || len(rs) != 1 || rs[0].User != "me@example.com" ||
		strings.Join(rs[0].Windows, ",") != "5 hours" {
		t.Fatalf("warmed %v, result %+v, want the unstarted 5-hour window of me@example.com", sent, rs)
	}
}
