package gateway

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// resetCallLogs forgets the lines the call log has written and the repeats
// it counts, so one test's calls don't hold or count another's.
func resetCallLogs(t *testing.T) {
	t.Helper()
	clear := func() {
		for _, l := range []*callLog{&failedLog, &answeredLog} {
			l.Lock()
			l.last = nil
			l.Unlock()
		}
	}
	clear()
	t.Cleanup(clear)
}

// A successful call leaves one line in the log, as a failed one does: its
// agent, model, provider, status and how long it took. Before, a gateway
// with MAGPIE_DEBUG off wrote only failures, so a service's journal and
// app.log had no trace of the requests it answered (T-401).
func TestAnsweredCallLogged(t *testing.T) {
	fresh(t)
	resetCallLogs(t)
	logs := catchLog(t)
	a := &scripted{replies: []reply{{200, "", chatOK}}}
	scriptedOn(t, "answ", provider.Chat, a)
	s := New()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"answ/m","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("User-Agent", "codex_cli_rs/0.160.0")
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	line := waitLogged(t, logs, "gateway: codex_cli_rs's call to answ/m on answ succeeded: 200 after ")
	if !strings.Contains(line, "gateway: codex_cli_rs's call to answ/m on answ succeeded: 200 after ") || !strings.HasSuffix(strings.TrimSpace(line), "s") {
		t.Fatalf("the line doesn't name the call and how long it took: %q", line)
	}
}

// A failed call still writes its failure line, and not an answered line
// beside it.
func TestFailedCallStillLogged(t *testing.T) {
	fresh(t)
	resetCallLogs(t)
	logs := catchLog(t)
	a := &scripted{replies: []reply{{400, "", `{"error":{"message":"messages: field required"}}`}}}
	scriptedOn(t, "failp", provider.Chat, a)
	s := New()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"failp/m","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("User-Agent", "codex_cli_rs/0.160.0")
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	line := waitLogged(t, logs, "gateway: codex_cli_rs's call to failp/m on failp failed: 400 after ")
	if strings.Contains(logs.String(), "succeeded:") {
		t.Fatalf("a failed call was logged as answered too:\n%s", logs.String())
	}
	if !strings.Contains(line, "messages: field required") {
		t.Fatalf("the failure line lost its reason: %q", line)
	}
}

// The same answer over and over is logged once a minute, with how many
// times it came in between, as a failure is, so a client asking in a loop
// can't fill the log.
func TestAnsweredCallLineOncePerMinute(t *testing.T) {
	resetCallLogs(t)
	c := Call{Agent: "codex", Model: "gpt-6.1-sol", Provider: "openai", Status: 200, Millis: 1200}
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	line, ok := answeredCallLine(c, now)
	if !ok || !strings.Contains(line, "codex's call to gpt-6.1-sol on openai succeeded: 200 after 1.2s") {
		t.Fatalf("first answer: %v %q", ok, line)
	}
	for i := range 3 {
		if _, ok := answeredCallLine(c, now.Add(time.Duration(i+1)*time.Second)); ok {
			t.Fatal("the same answer was logged again within the minute")
		}
	}
	other := c
	other.Status = 201
	if _, ok := answeredCallLine(other, now.Add(time.Second)); !ok {
		t.Fatal("another answer was held with the first")
	}
	line, ok = answeredCallLine(c, now.Add(time.Minute+time.Second))
	if !ok || !strings.Contains(line, "and 3 times more like it") {
		t.Fatalf("after the minute: %v %q", ok, line)
	}
	for _, bad := range []Call{
		{Status: 502, Model: "x", Error: "upstream broke"},
		{Status: 200, Model: "x", Error: "reply cut"},
		{Model: "x"}, // no status: not a call the gateway answered
	} {
		if _, ok := answeredCallLine(bad, now); ok {
			t.Fatalf("%+v was logged as answered", bad)
		}
	}
}
