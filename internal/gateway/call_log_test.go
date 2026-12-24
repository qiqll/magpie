package gateway

import (
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// resetCallLogs forgets the lines the call log has written and the repeats
// it counts, so one test's calls don't hold or count another's.
func resetCallLogs(t *testing.T) {
	t.Helper()
	reset := func() {
		for _, l := range []*callLog{&failedLog, &answeredLog} {
			l.Lock()
			l.last = nil
			l.Unlock()
		}
	}
	reset()
	t.Cleanup(reset)
}

// A successful call leaves one line in the log, as a failed one does: its
// agent, model, provider, status and how long it took. Before, a gateway
// with MAGPIE_DEBUG off wrote only failures, so a service's journal and
// app.log had no trace of the requests it answered (T-401).
func TestCallLogAnsweredLogged(t *testing.T) {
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
func TestCallLogFailedStillLogged(t *testing.T) {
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

// record writes one line for the first of two alike answers, and counts
// the second into the next; with MAGPIE_DEBUG on it writes the raw debug
// line alone, as before.
func TestCallLogRecordAnsweredOncePerMinute(t *testing.T) {
	fresh(t)
	resetCallLogs(t)
	logs := catchLog(t)
	s := New()
	c := Call{Agent: "logtest", Model: "answered-m", Provider: "logp", Status: 200, Millis: 12}
	s.record(c)
	s.record(c)
	if n := strings.Count(logs.String(), "succeeded:"); n != 1 {
		t.Fatalf("%d answered lines for two alike calls, want 1:\n%s", n, logs.String())
	}
	s.debug = true
	logs2 := catchLog(t)
	s.record(c)
	if strings.Contains(logs2.String(), "succeeded:") || !strings.Contains(logs2.String(), "→") {
		t.Fatalf("with debug on, the line should be the raw one alone: %q", logs2.String())
	}
}

// The same answer over and over is logged once a minute, with how many
// times it came in between, as a failure is, so a client asking in a loop
// can't fill the log.
func TestCallLogAnsweredLineOncePerMinute(t *testing.T) {
	resetCallLogs(t)
	c := Call{Agent: "logtest", Model: "answered-m", Provider: "logp", Status: 200, Millis: 1200}
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	line, ok := answeredCallLine(c, now)
	if !ok || !strings.Contains(line, "logtest's call to answered-m on logp succeeded: 200 after 1.2s") {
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
		{Status: 302, Model: "x"},
		{Status: 199, Model: "x"},
		{Model: "x"}, // no status: not a call the gateway answered
	} {
		if _, ok := answeredCallLine(bad, now); ok {
			t.Fatalf("%+v was logged as answered", bad)
		}
	}
}

// A key whose repeats wait to be reported survives the map's cleanup, so
// the next line still says how many came in between; and a new key beyond
// callLogMost is held, so a client changing its key every request can't
// grow the map or fill the log.
func TestCallLogKeepsSkippedAndCapsKeys(t *testing.T) {
	resetCallLogs(t)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	c := Call{Agent: "logtest", Model: "answered-m", Provider: "logp", Status: 200, Millis: 10}
	if _, ok := answeredCallLine(c, now); !ok {
		t.Fatal("the first answer wasn't logged")
	}
	for i := range 5 {
		answeredCallLine(c, now.Add(time.Duration(i+1)*time.Second))
	}
	at := now.Add(30 * time.Second)
	for i := range callLogMost + 20 {
		answeredCallLine(Call{Agent: "fill" + strconv.Itoa(i), Model: "m", Provider: "p", Status: 200}, at)
	}
	answeredLog.Lock()
	n := len(answeredLog.last)
	answeredLog.Unlock()
	if n > callLogMost {
		t.Fatalf("the log holds %d keys, over callLogMost %d", n, callLogMost)
	}
	line, ok := answeredCallLine(c, now.Add(time.Minute+time.Second))
	if !ok || !strings.Contains(line, "and 5 times more like it") {
		t.Fatalf("the waiting count was lost in cleanup: %v %q", ok, line)
	}
	// a clock that went back doesn't hold the key for good
	before := now.Add(-time.Hour)
	if _, ok := answeredCallLine(c, before); !ok {
		t.Fatal("a time before the last line held the key")
	}
}
