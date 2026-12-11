package gateway

// A conversation an account never answered, arriving with a long history
// already, is compressed before it is sent there (T-358): an API key model
// summarizes what came before its last turns, and the account goes on from
// a session of the summary and those turns (--resume), never told the
// whole conversation (compressForeign). The owner asked for it after an
// account was banned for receiving, on its first request, a conversation
// of ~300K tokens that began elsewhere (2026-12-11).

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// compressOn turns the compression on with ref as its model, as Settings ›
// Growth policy saves it (settings/compress-foreign).
func compressOn(t *testing.T, on bool, ref string) {
	t.Helper()
	s := settings.Load()
	s.CompressForeign = on
	s.CompressModel = ref
	if err := settings.Save(s); err != nil {
		t.Fatal(err)
	}
}

// summarizer is an upstream answering each ask with a summary, or failing
// when fail is set; what it is sent is kept.
type summarizer struct {
	mu     sync.Mutex
	fail   bool
	bodies []string
}

func (u *summarizer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	u.mu.Lock()
	u.bodies = append(u.bodies, string(body))
	fail := u.fail
	u.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if fail {
		w.WriteHeader(500)
		io.WriteString(w, `{"error":{"message":"the summarizer is down"}}`)
		return
	}
	io.WriteString(w, `{"id":"x","choices":[{"index":0,"message":{"role":"assistant","content":"SUMMARY FROM PROBE: the user asked about t1 and t2."},"finish_reason":"stop"}]}`)
}

func (u *summarizer) sent() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.bodies...)
}

// compressed is a harness with an API key provider "probe" whose "cheap"
// model is the summarizer, both on the settings and saved.
func compressed(t *testing.T, script string) (*resumeHarness, *summarizer) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for Claude Code")
	}
	h := tuiScriptHarness(t, script)
	u := &summarizer{}
	up := httptest.NewServer(u)
	t.Cleanup(up.Close)
	if err := provider.Save(provider.Provider{ID: "probe", Name: "Probe", Chat: up.URL + "/v1", Key: "key", Models: []string{"cheap"}}); err != nil {
		t.Fatal(err)
	}
	compressOn(t, true, "probe/cheap")
	// a summary kept from another test isn't this test's
	summaryCache.Lock()
	summaryCache.m = nil
	summaryCache.Unlock()
	return h, u
}

// realRuns is each run's log, a --version check left out.
func realRuns(h *resumeHarness) map[string]string {
	out := map[string]string{}
	for pid, l := range h.runs() {
		if strings.HasPrefix(l, "args --version") {
			continue
		}
		out[pid] = l
	}
	return out
}

// sessionText is the session file sid of config's, as it is written.
func sessionText(t *testing.T, config, sid string) string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(config, "projects", "*", sid+".jsonl"))
	if len(files) != 1 {
		t.Fatalf("%d files for session %s, want 1", len(files), sid)
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// longTurn is a user turn of ~25K tokens, so that five of them are a
// conversation past compressFrom.
func longTurn(mark string) string {
	return mark + ": " + strings.Repeat("the work goes on. ", 5200)
}

// A long conversation a new account is given is summarized by the API key
// model first, and the account's run resumes a session of the summary and
// the last three turns, told the turn alone; the summary is asked the
// older turns only, and the conversation after goes on in the same run.
func TestClaudeCompressesAConversationItNeverAnswered(t *testing.T) {
	h, u := compressed(t, "")
	h.ask("rules", longTurn("t1"), longTurn("t2"), longTurn("t3"), longTurn("t4"), longTurn("t5"))

	sent := u.sent()
	if len(sent) != 1 {
		t.Fatalf("summarizer asked %d times, want 1:\n%s", len(sent), strings.Join(sent, "\n"))
	}
	if !strings.Contains(sent[0], "t2") || strings.Contains(sent[0], "t3") || strings.Contains(sent[0], "t5") {
		t.Fatalf("the summary was asked the wrong turns:\n%.300s", sent[0])
	}
	if !strings.Contains(sent[0], `"model":"cheap"`) {
		t.Fatalf("the summary wasn't asked of the configured model:\n%.300s", sent[0])
	}

	runs := realRuns(h)
	if len(runs) != 1 {
		t.Fatalf("%d runs", len(runs))
	}
	for _, log := range runs {
		args, _, _ := strings.Cut(log, "\n")
		_, sid, ok := strings.Cut(args, "--resume ")
		if !ok {
			t.Fatalf("the run resumed nothing:\n%s", args)
		}
		b := sessionText(t, h.config, sid)
		if !strings.Contains(b, "SUMMARY FROM PROBE") {
			t.Fatalf("the resumed session has no summary:\n%.600s", b)
		}
		if !strings.Contains(b, "t4") || strings.Contains(b, "t1:") || strings.Contains(b, "t2:") {
			t.Fatalf("the resumed session kept the wrong turns:\n%.600s", b)
		}
		told := log[strings.Index(log, "\ntold "):]
		if !strings.Contains(told, "t5") || strings.Contains(told, "t4") {
			t.Fatalf("the run was told more than the turn:\n%.600s", told)
		}
	}

	// the conversation after goes on in its run, told the turn alone
	before := len(realRuns(h))
	h.ask("rules", longTurn("t1"), longTurn("t2"), longTurn("t3"), longTurn("t4"), longTurn("t5"), longTurn("t6"))
	if n := len(realRuns(h)); n != before {
		t.Fatalf("%d runs after the next turn, want %d: the conversation's own", n, before)
	}
}

// A summary that fails is the turn's failure: nothing is sent to the
// account whole instead, and no run starts.
func TestClaudeCompressionFailureRefusesTheTurn(t *testing.T) {
	h, u := compressed(t, "")
	u.mu.Lock()
	u.fail = true
	u.mu.Unlock()
	code, msg := h.askCode("rules", longTurn("t1"), longTurn("t2"), longTurn("t3"), longTurn("t4"), longTurn("t5"))
	if code != 502 || !strings.Contains(msg, "compress") {
		t.Fatalf("%d %s", code, msg)
	}
	if runs := realRuns(h); len(runs) != 0 {
		t.Fatalf("%d runs started for a turn that wasn't compressed:\n%v", len(runs), runs)
	}
}

// A run that can't go on from the compressed session refuses the turn: it
// isn't told the conversation whole, which compression exists to avoid.
func TestClaudeCompressionRefusesRatherThanTellItWhole(t *testing.T) {
	h, _ := compressed(t, `case " $* " in *" --resume "*) exit 1;; esac`)
	code, msg := h.askCode("rules", longTurn("t1"), longTurn("t2"), longTurn("t3"), longTurn("t4"), longTurn("t5"))
	if code != 502 {
		t.Fatalf("%d %s", code, msg)
	}
	for pid, l := range realRuns(h) {
		if strings.Contains(l, "told ") {
			t.Fatalf("run %s was told the conversation after the session failed:\n%.400s", pid, l)
		}
	}
}

// compressApplies leaves the turn as it is with the switch off, with no
// model picked, for a client placing its own cache marks, and for a
// conversation under compressFrom.
func TestCompressApplies(t *testing.T) {
	fresh(t)
	claudeTUIRuns = true
	t.Cleanup(func() { claudeTUIRuns = false })
	p := provider.Provider{ID: "claude", Account: &provider.Account{Agent: "claude", User: "a"}}
	long := &Request{System: "rules"}
	for i := 0; i < 5; i++ {
		long.Messages = append(long.Messages, Message{Role: "user", Parts: []Part{{Kind: Text, Text: strings.Repeat("x", 100_000)}}})
	}
	short := &Request{Messages: []Message{{Role: "user", Parts: []Part{{Kind: Text, Text: "hi"}}}}}
	for _, c := range []struct {
		name string
		on   bool
		ref  string
		req  *Request
		want bool
	}{
		{"on, long", true, "probe/cheap", long, true},
		{"off", false, "probe/cheap", long, false},
		{"no model", true, "", long, false},
		{"short", true, "probe/cheap", short, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			compressOn(t, c.on, c.ref)
			if got := compressApplies(c.req, p); got != c.want {
				t.Fatalf("compressApplies %v, want %v", got, c.want)
			}
		})
	}
	compressOn(t, true, "probe/cheap")
	marks := *long
	marks.clientCache = &clientCache{}
	if compressApplies(&marks, p) {
		t.Fatal("a client placing its own cache marks is compressed")
	}
	sub := provider.Provider{ID: "claude", Account: &provider.Account{Agent: "claude", User: "a"}}
	if compressApplies(long, sub) != true {
		t.Fatal("a subscription's long turn isn't compressed with the switch on")
	}
}
