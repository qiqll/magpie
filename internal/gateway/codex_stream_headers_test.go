package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// A streaming 200 from the ChatGPT backend says no Content-Type, and
// codexUpstreamOn only set text/event-stream when a holdWriter was
// attached: a turn whose retries were spent on overloads, with no fallback
// left, went out with an empty Content-Type, and a Responses WebSocket
// client buffered the whole SSE stream and answered 502 "the reply was
// neither a stream nor a response" (WaiooT on X). Cache-Control and
// X-Accel-Buffering keep intermediate proxies from buffering it too.
func TestCodexMainCodexUpstreamStreamHeaders(t *testing.T) {
	o := &overloadedBackend{replies: []reply{
		{529, "application/json", overloadedStatus},
		{529, "application/json", overloadedStatus},
		{200, "", codexAnswer},
	}}
	oneCodexAccount(t, o)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", CodexPath+"/responses", strings.NewReader(oneAccountTurn))
	req.Header.Set("Authorization", "Bearer chatgpt-token")
	req.Header.Set("chatgpt-account-id", "acct-1")
	req.Header.Set("User-Agent", "codex_cli_rs/0.166.0")
	New().Handler().ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "hello") {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Errorf("Content-Type %q, want text/event-stream", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("Cache-Control %q, want no-cache", got)
	}
	if got := rec.Header().Get("X-Accel-Buffering"); got != "no" {
		t.Errorf("X-Accel-Buffering %q, want no", got)
	}
}

// A backend that says its own Cache-Control and X-Accel-Buffering keeps
// them: only an unset one is filled in.
func TestCodexMainCodexUpstreamStreamHeadersKeepsUpstreams(t *testing.T) {
	codexSignedIn(t)
	var n int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		n++
		if n <= 2 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(529)
			io.WriteString(w, overloadedStatus)
			return
		}
		w.Header()["Content-Type"] = nil
		w.Header().Set("Cache-Control", "private")
		w.Header().Set("X-Accel-Buffering", "yes")
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, codexAnswer)
	}))
	t.Cleanup(up.Close)
	was := provider.CodexBase
	provider.CodexBase = up.URL + "/backend-api/codex"
	t.Cleanup(func() { provider.CodexBase = was })
	pause := retryPause
	retryPause = time.Millisecond
	t.Cleanup(func() { retryPause = pause })
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", CodexPath+"/responses", strings.NewReader(oneAccountTurn))
	req.Header.Set("Authorization", "Bearer chatgpt-token")
	req.Header.Set("chatgpt-account-id", "acct-1")
	req.Header.Set("User-Agent", "codex_cli_rs/0.166.0")
	New().Handler().ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "hello") {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Errorf("Content-Type %q, want text/event-stream", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "private" {
		t.Errorf("Cache-Control %q, want private kept", got)
	}
	if got := rec.Header().Get("X-Accel-Buffering"); got != "yes" {
		t.Errorf("X-Accel-Buffering %q, want yes kept", got)
	}
}
