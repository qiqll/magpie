package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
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
