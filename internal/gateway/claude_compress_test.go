package gateway

// A conversation an account never answered, arriving with a long history
// already, is compressed before it is sent there (T-358): an API key model
// summarizes what came before its last turns, and the account goes on from
// a session of the summary and those turns (--resume), never told the
// whole conversation (compressForeign). The owner asked for it after an
// account was banned for receiving, on its first request, a conversation
// of ~300K tokens that began elsewhere (2026-12-11).

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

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
	asked  func() // run on each ask, before it is answered
}

func (u *summarizer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	u.mu.Lock()
	u.bodies = append(u.bodies, string(body))
	fail, asked := u.fail, u.asked
	u.mu.Unlock()
	if asked != nil {
		asked()
	}
	w.Header().Set("Content-Type", "application/json")
	if fail {
		w.WriteHeader(500)
		io.WriteString(w, `{"error":{"message":"the summarizer is down"}}`)
		return
	}
	io.WriteString(w, `{"id":"x","choices":[{"index":0,"message":{"role":"assistant","content":"SUMMARY FROM PROBE: the user asked about t1 and t2, and Nightjar."},"finish_reason":"stop"}]}`)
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
	return compressedWith(t, tuiScriptHarness(t, script))
}

// compressedPrint is compressed on a Claude Code run the -p way: the
// interactive mode off, as when it is turned off or can't run here.
func compressedPrint(t *testing.T) (*resumeHarness, *summarizer) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for Claude Code")
	}
	claudeTUIRuns = false
	h := newScriptHarness(t, "ok", "")
	return compressedWith(t, h)
}

func compressedWith(t *testing.T, h *resumeHarness) (*resumeHarness, *summarizer) {
	t.Helper()
	return h, summarizerOn(t)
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
// conversation past the 100K it is compressed from (settings.CompressFromTokens).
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
	// the older turns start it (its middle past compressBudget is left
	// out); the kept ones are not in it at all
	if !strings.Contains(sent[0], "t1") || strings.Contains(sent[0], "t3") || strings.Contains(sent[0], "t5") {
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

// The conversation put to the summarizer has the user's redaction
// applied: a word the user masks isn't sent to the vendor magpie picked.
func TestClaudeCompressionMasksTheConversation(t *testing.T) {
	h, u := compressed(t, "")
	if err := settings.Save(settings.Settings{Redact: true, RedactWords: []string{"Nightjar"}, CompressForeign: true, CompressModel: "probe/cheap"}); err != nil {
		t.Fatal(err)
	}
	h.ask("rules", longTurn("t1 Nightjar"), longTurn("t2"), longTurn("t3"), longTurn("t4"), longTurn("t5"))
	sent := u.sent()
	if len(sent) != 1 {
		t.Fatalf("summarizer asked %d times, want 1", len(sent))
	}
	if strings.Contains(sent[0], "Nightjar") {
		t.Fatalf("the masked word went to the summarizer:\n%.300s", sent[0])
	}
	if !strings.Contains(sent[0], "{{") {
		t.Fatalf("nothing was masked in what the summarizer was sent:\n%.300s", sent[0])
	}
	// and the account's session never carries what the vendor put back
	for _, l := range realRuns(h) {
		args, _, _ := strings.Cut(l, "\n")
		_, sid, ok := strings.Cut(args, "--resume ")
		if !ok {
			continue
		}
		if b := sessionText(t, h.config, sid); strings.Contains(b, "Nightjar") {
			t.Fatalf("the word came back in the resumed session:\n%.600s", b)
		}
	}
}

// The compression is the switch's and the first turn's: off, a long
// conversation a new account is given is not summarized; and one the
// account has answered already goes on in its run, long as it grows.
func TestClaudeCompressionOnlyTheFirstTurn(t *testing.T) {
	h, u := compressed(t, "")
	compressOn(t, false, "probe/cheap")
	h.ask("rules", longTurn("t1"), longTurn("t2"), longTurn("t3"), longTurn("t4"), longTurn("t5"))
	if sent := u.sent(); len(sent) != 0 {
		t.Fatalf("the summarizer was asked with the switch off:\n%.300s", sent[0])
	}

	h2, u2 := compressed(t, "")
	// the account answers it turn by turn, and it grows past the threshold
	// there: its turns are not compressed, they go on in that one run
	said := []string{"a1"}
	h2.ask("rules", said...)
	for i := 2; i <= 5; i++ {
		said = append(said, longTurn(fmt.Sprintf("t%d", i)))
		h2.ask("rules", said...)
	}
	if sent := u2.sent(); len(sent) != 0 {
		t.Fatalf("a conversation the account answered was summarized:\n%.300s", sent[0])
	}
	if n := len(realRuns(h2)); n != 1 {
		t.Fatalf("%d runs, want the conversation's own", n)
	}
}

// A long conversation with only two user turns is compressed too: the
// first turn and its answer are summarized, the last turn kept. One user
// turn alone is the conversation's own request and is never summarized.
func TestClaudeCompressionWithFewTurns(t *testing.T) {
	h, u := compressed(t, "")
	first := longTurn("t1") + " " + longTurn("t1b") + " " + longTurn("t1c")
	last := longTurn("t2") + " " + longTurn("t2b")
	h.ask("rules", first, last)
	sent := u.sent()
	if len(sent) != 1 {
		t.Fatalf("summarizer asked %d times, want 1:\n%v", len(sent), sent)
	}
	if !strings.Contains(sent[0], "t1") || strings.Contains(sent[0], "t2:") {
		t.Fatalf("the summary was asked the wrong turns:\n%.300s", sent[0])
	}

	// one user turn: nothing before it to summarize
	h2, u2 := compressed(t, "")
	h2.ask("rules", first+last)
	if sent := u2.sent(); len(sent) != 0 {
		t.Fatalf("a single turn was summarized:\n%.300s", sent[0])
	}
}

// The summary is asked the conversation's text alone: no system prompt of
// the client's, and a tool's answers are in it (they are what a long
// agent conversation found).
func TestConversationText(t *testing.T) {
	msgs := []Message{
		{Role: "user", Parts: []Part{{Kind: Text, Text: "what is here"}}},
		{Role: "assistant", Parts: []Part{{Kind: ToolCall, Name: "read", Args: []byte(`{"path":"x"}`), CallID: "c1"}}},
		{Role: "user", Parts: []Part{{Kind: ToolResult, CallID: "c1", Text: "the file says hello"}}},
		{Role: "assistant", Parts: []Part{{Kind: Text, Text: "it says hello"}}},
	}
	got := conversationText(msgs)
	for _, want := range []string{"what is here", "called read", "the file says hello", "it says hello"} {
		if !strings.Contains(got, want) {
			t.Fatalf("conversationText lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "rules") {
		t.Fatalf("conversationText has a system prompt:\n%s", got)
	}
}

// A summary kept from a conversation is asked again only for other text:
// two conversations with the same older turns share it.
func TestClaudeCompressionKeepsOneSummary(t *testing.T) {
	h, u := compressed(t, "")
	h.ask("rules", longTurn("t1"), longTurn("t2"), longTurn("t3"), longTurn("t4"), longTurn("t5"))
	h.ask("rules", longTurn("t1"), longTurn("t2"), longTurn("t3"), longTurn("t4"), longTurn("t6"))
	if sent := u.sent(); len(sent) != 1 {
		t.Fatalf("summarizer asked %d times, want 1", len(sent))
	}
}

// A -p turn is told the compressed conversation as one message: the
// interactive mode is where a session is resumed, and a turn that can't be
// is still never told the history it began with.
func TestClaudeCompressionOnAPrintTurn(t *testing.T) {
	h, u := compressedPrint(t)
	h.ask("rules", longTurn("t1"), longTurn("t2"), longTurn("t3"), longTurn("t4"), longTurn("t5"))
	if sent := u.sent(); len(sent) != 1 {
		t.Fatalf("summarizer asked %d times, want 1", len(sent))
	}
	runs := realRuns(h)
	if len(runs) != 1 {
		t.Fatalf("%d runs, want 1", len(runs))
	}
	for _, l := range runs {
		told := l
		if i := strings.Index(l, "told "); i >= 0 {
			told = l[i:]
		}
		if !strings.Contains(told, "This conversation began before this account saw it") {
			t.Fatalf("the -p run was not told the compressed conversation:\n%.600s", told)
		}
		if strings.Contains(told, "t1:") || strings.Contains(told, "t2:") {
			t.Fatalf("the -p run was told the turns that were summarized:\n%.600s", told)
		}
	}
}

// askMessages sends a turn of msgs (the messages array as JSON, in
// Anthropic's shape) and gives back the code and message.
func (h *resumeHarness) askMessages(system, msgs string) (int, string) {
	body := `{"model":"claude-sonnet-5","max_tokens":100,"system":"` + system + `","tools":[{"name":"read","input_schema":{"type":"object"}}],"messages":[` + msgs + `]}`
	var u Usage
	return h.s.serveClaudeSubscription(httptest.NewRecorder(), httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body)), provider.Anthropic, h.p, "claude-sonnet-5", []byte(body), &u)
}

// A long conversation whose every reply calls a tool has no session to
// write (replaySession's nil): its compressed form is told as one message,
// and the conversation's keys stay the client's, so the next turn goes on
// in the same run rather than starting another.
func TestClaudeCompressionToldAsOneMessageKeepsTheRun(t *testing.T) {
	h, u := compressed(t, "")
	parts := []string{fmt.Sprintf(`{"role":"user","content":%q}`, longTurn("t1"))}
	for i := 0; i < 4; i++ {
		parts = append(parts,
			fmt.Sprintf(`{"role":"assistant","content":[{"type":"tool_use","id":"c%d","name":"read","input":{"path":"x"}}]}`, i),
			fmt.Sprintf(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"c%d","content":%q}]}`, i, longTurn(fmt.Sprintf("r%d", i))))
	}
	parts = append(parts, `{"role":"user","content":"go on"}`)
	if code, msg := h.askMessages("rules", strings.Join(parts, ",")); code != 200 {
		t.Fatalf("%d %s", code, msg)
	}
	if sent := u.sent(); len(sent) != 1 {
		t.Fatalf("summarizer asked %d times, want 1", len(sent))
	}
	runs := realRuns(h)
	if len(runs) != 1 {
		t.Fatalf("%d runs, want 1", len(runs))
	}
	for _, l := range runs {
		if !strings.Contains(l, "This conversation began before this account saw it") {
			t.Fatalf("the run was not told the compressed conversation:\n%.600s", l)
		}
	}

	// the next turn of the same conversation goes on in that run
	parts = append(parts, `{"role":"assistant","content":"ok"}`, `{"role":"user","content":"go on 2"}`)
	if code, msg := h.askMessages("rules", strings.Join(parts, ",")); code != 200 {
		t.Fatalf("%d %s", code, msg)
	}
	if n := len(realRuns(h)); n != 1 {
		t.Fatalf("%d runs after the next turn, want the same one", n)
	}
	if sent := u.sent(); len(sent) != 1 {
		t.Fatalf("summarizer asked again: %d", len(sent))
	}
}

// A summary that fails is the turn's failure// account whole instead, and no run starts.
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

func TestClaudeCompressionDoesNotFallbackToSubscription(t *testing.T) {
	h, u := compressed(t, "")
	sub := provider.Provider{ID: "claude-sub", Name: "Claude", Key: "subscription-token", Models: []string{"claude-sonnet-5"}, Anthropic: "https://example.invalid", Account: &provider.Account{Agent: "claude", User: "sub@example.com", Plan: "max"}}
	if err := provider.Save(sub); err != nil {
		t.Fatal(err)
	}
	if err := provider.SaveGroup(provider.Group{ID: "summary-fallback", Name: "Summary fallback", Members: []string{"claude-sub/claude-sonnet-5"}}); err != nil {
		t.Fatal(err)
	}
	api, err := provider.Find("probe")
	if err != nil {
		t.Fatal("probe provider missing")
	}
	api.Fallback = []string{"group/summary-fallback"}
	if err := provider.Save(*api); err != nil {
		t.Fatal(err)
	}
	h.ask("rules", longTurn("t1"), longTurn("t2"), longTurn("t3"), longTurn("t4"), longTurn("t5"))
	if len(u.sent()) != 1 {
		t.Fatalf("API summarizer calls: %d, want exactly one", len(u.sent()))
	}
	if runs := realRuns(h); len(runs) == 0 {
		t.Fatal("expected original Claude Code request after successful API summary")
	}
}

// savedClaudeFor saves a Claude account user beside Claude Code's own
// (logins.json), signed in with an OAuth token still in date, and is its
// provider as routing lists it.
func savedClaudeFor(t *testing.T, user string) provider.Provider {
	t.Helper()
	auth := map[string]any{"claudeAiOauth": map[string]any{"accessToken": "tok-" + user, "refreshToken": "tok-" + user + "-refresh",
		"expiresAt": time.Now().Add(8 * time.Hour).UnixMilli(), "subscriptionType": "max"}}
	path := filepath.Join(filepath.Dir(provider.Path()), "logins.json")
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, mustJSON([]map[string]any{{"agent": "claude", "user": user, "plan": "max", "on": true, "seen": time.Now(), "auth": auth,
		"profile": map[string]any{"emailAddress": user, "accountUuid": "uuid-" + user}}}), 0o600); err != nil {
		t.Fatal(err)
	}
	provider.ForgetAccounts()
	t.Cleanup(provider.ForgetAccounts) // this HOME's accounts aren't the next test's
	for _, p := range provider.Accounts() {
		if p.Account != nil && p.Account.Agent == "claude" && p.Account.User == user {
			return p
		}
	}
	t.Fatalf("no provider for the saved Claude account %s", user)
	return provider.Provider{}
}

// lapsedNow marks the saved account user as one to be signed in again, as
// lapseSaved does, from a goroutine that isn't the test's: its error is
// returned, not failed on.
func lapsedNow(user string) (string, error) {
	path := filepath.Join(filepath.Dir(provider.Path()), "logins.json")
	var ls []map[string]any
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(raw, &ls); err != nil {
		return "", err
	}
	why := user + "'s sign-in has expired — add the account again to use it"
	for _, l := range ls {
		if l["user"] == user {
			l["lapsed"] = why
		}
	}
	if err := os.WriteFile(path, mustJSON(ls), 0o600); err != nil {
		return "", err
	}
	provider.ForgetAccounts()
	return why, nil
}

// holdUser holds user from now for the default length, as another of
// their requests answered authentication_failed would (startAuthHold),
// and is when it ends.
func holdUser(user string, now time.Time) (time.Time, error) {
	until := now.Add(time.Duration(settings.DefaultAuthHoldHours) * time.Hour)
	return until, editAuthHolds(func(hs []AuthHold) []AuthHold {
		return append(hs, AuthHold{Kind: "user", Who: user, At: now, Until: until, Provider: "claude", Account: "other@example.com"})
	})
}

// fiveLongTurns is a conversation past the threshold it is compressed
// from, as an Anthropic request of model, each turn answered "ok".
func fiveLongTurns(model string) string {
	var msgs []string
	for i := 1; i <= 5; i++ {
		if i > 1 {
			msgs = append(msgs, `{"role":"assistant","content":"ok"}`)
		}
		msgs = append(msgs, fmt.Sprintf(`{"role":"user","content":%q}`, longTurn(fmt.Sprintf("t%d", i))))
	}
	return `{"model":"` + model + `","max_tokens":100,"system":"rules","messages":[` + strings.Join(msgs, ",") + `]}`
}

// An account that has to be signed in again by the time its conversation
// is summarized is never started on (T-369): its turn is the 502 routing
// reads as a lapse (lapsedTry), and no Claude Code runs to be told "Login
// expired" after the wait. Signed in again, the same turn runs.
func TestClaudeCompressLapsedMeanwhileStartsNoRun(t *testing.T) {
	h, u := compressed(t, "")
	h.p = savedClaudeFor(t, "b@example.com")
	var why string
	var lapseErr error
	u.mu.Lock()
	u.asked = func() {
		w, err := lapsedNow("b@example.com")
		u.mu.Lock()
		why, lapseErr = w, err
		u.mu.Unlock()
	}
	u.mu.Unlock()
	turns := []string{longTurn("t1"), longTurn("t2"), longTurn("t3"), longTurn("t4"), longTurn("t5")}
	code, msg := h.askCode("rules", turns...)
	u.mu.Lock()
	u.asked = nil
	u.mu.Unlock()
	if lapseErr != nil {
		t.Fatal(lapseErr)
	}
	if code != http.StatusBadGateway || why == "" || !strings.Contains(msg, why) {
		t.Fatalf("%d %s", code, msg)
	}
	if !lapsedTry(candidate{p: h.p}, code, []byte(msg)) {
		t.Fatalf("the refusal isn't read as a lapse, so no other account takes it: %d %s", code, msg)
	}
	if sent := u.sent(); len(sent) != 1 {
		t.Fatalf("summarizer asked %d times, want 1", len(sent))
	}
	if runs := realRuns(h); len(runs) != 0 {
		t.Fatalf("Claude Code started on a lapsed account:\n%v", runs)
	}

	// signed in again (the mark gone): the summary kept, the run starts
	h.p = savedClaudeFor(t, "b@example.com")
	if code, msg := h.askCode("rules", turns...); code != 200 {
		t.Fatalf("signed in again: %d %s", code, msg)
	}
	if runs := realRuns(h); len(runs) != 1 {
		t.Fatalf("%d runs signed in again, want 1", len(runs))
	}
}

// An account Anthropic answered authentication_failed while its
// conversation was summarized (another turn of it, say) rests, and is not
// started on: the turn is refused as Token refuses a resting account.
func TestClaudeCompressAuthFailedMeanwhileStartsNoRun(t *testing.T) {
	h, u := compressed(t, "")
	h.p = savedClaudeFor(t, "b@example.com")
	u.mu.Lock()
	u.asked = func() {
		if err := provider.SetLoginAuthFailed("claude", "b@example.com", time.Now()); err != nil {
			t.Error(err)
		}
	}
	u.mu.Unlock()
	code, msg := h.askCode("rules", longTurn("t1"), longTurn("t2"), longTurn("t3"), longTurn("t4"), longTurn("t5"))
	if code != http.StatusBadGateway || !strings.Contains(msg, provider.ErrAccountAuthFailed.Error()) {
		t.Fatalf("%d %s", code, msg)
	}
	if sent := u.sent(); len(sent) != 1 {
		t.Fatalf("summarizer asked %d times, want 1", len(sent))
	}
	if runs := realRuns(h); len(runs) != 0 {
		t.Fatalf("Claude Code started on a resting account:\n%v", runs)
	}
}

// A caller held by the time its turn would be compressed (another of its
// requests met authentication_failed after this one came in) is told the
// hold's 429: the summarizer isn't asked, and no Claude Code runs.
func TestClaudeCompressNotAskedForACallerHeld(t *testing.T) {
	h, u := compressed(t, "")
	now := time.Now().Truncate(time.Second)
	holdClockAt(t, now)
	until, err := holdUser("bob", now)
	if err != nil {
		t.Fatal(err)
	}
	body := fiveLongTurns("claude-sonnet-5")
	r := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body))
	r.Header.Set(UserHeader, "bob")
	rec := httptest.NewRecorder()
	var usage Usage
	h.s.serveClaudeSubscription(rec, r, provider.Anthropic, h.p, "claude-sonnet-5", []byte(body), &usage)
	heldAnswer(t, rec, until, now)
	if usage.ErrType != heldErrType {
		t.Fatalf("the try's ErrType %q, want %q", usage.ErrType, heldErrType)
	}
	if sent := u.sent(); len(sent) != 0 {
		t.Fatalf("summarizer asked %d times for a caller held", len(sent))
	}
	if runs := realRuns(h); len(runs) != 0 {
		t.Fatalf("Claude Code started for a caller held:\n%v", runs)
	}
}

// firstAnswers is claudeSubscriptionFirstSays's first account answering
// as its other does, "pong".
const firstAnswers = `    echo '{"type":"stream_event","event":{"type":"message_start","message":{"id":"m","model":"claude-sonnet-5","usage":{"input_tokens":1}}}}'
    echo '{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"pong"}}}'
    echo '{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}}'
    echo '{"type":"stream_event","event":{"type":"message_stop"}}'
    echo '{"type":"result","subtype":"success","is_error":false,"result":"pong"}'
`

// summarizerOn is an API key provider "probe" whose "cheap" model is the
// summarizer, set as the compression's model.
func summarizerOn(t *testing.T) *summarizer {
	t.Helper()
	u := &summarizer{}
	up := httptest.NewServer(u)
	t.Cleanup(up.Close)
	if err := provider.Save(provider.Provider{ID: "probe", Name: "Probe", Chat: up.URL + "/v1", Key: "key", Models: []string{"cheap"}, Contexts: map[string]int{"cheap": 64_000}}); err != nil {
		t.Fatal(err)
	}
	compressOn(t, true, "probe/cheap")
	// a summary kept from another test isn't this test's
	summaryCache.Lock()
	summaryCache.m = nil
	summaryCache.Unlock()
	return u
}

// Through routing, with two Claude accounts: a caller held while its turn
// was compressed for the first is told the hold's 429, and the second
// account is never asked (the wall auth_hold.go keeps: what got the first
// account refused goes with the request to every account it reaches).
func TestClaudeCompressCallerHeldMeanwhileAsksNoOtherAccount(t *testing.T) {
	log := claudeSubscriptionFirstSays(t, firstAnswers)
	u := summarizerOn(t)
	now := time.Now().Truncate(time.Second)
	holdClockAt(t, now)
	var until time.Time
	var holdErr error
	u.mu.Lock()
	u.asked = func() {
		x, err := holdUser("bob", now)
		u.mu.Lock()
		until, holdErr = x, err
		u.mu.Unlock()
	}
	u.mu.Unlock()
	s := New()
	rec := postAt(s, "/v1/messages", fiveLongTurns("claude/claude-sonnet-5"), map[string]string{UserHeader: "bob"})
	u.mu.Lock()
	u.asked = nil
	u.mu.Unlock()
	if holdErr != nil {
		t.Fatal(holdErr)
	}
	heldAnswer(t, rec, until, now)
	// "own" alone: the version compressForeign asks Claude Code
	// (claudePrintWhy), which the fake logs as the own account's; a run
	// on it would log it again, one on the spare "tok-spare"
	if runs := runsOf(t, log); runs != "own" {
		t.Fatalf("Claude Code ran for a caller held: %q", runs)
	}
	if sent := u.sent(); len(sent) != 1 {
		t.Fatalf("summarizer asked %d times, want 1: the second account was given the turn", len(sent))
	}
	// one try: the hold's 429 isn't the account's limit, so it doesn't
	// rest and nothing after it is asked
	if tries := turnTries(s); len(tries) != 1 || tries[0].Fail != failAuth {
		t.Fatalf("%d tries, want the first account's alone: %+v", len(tries), tries)
	}
}

// Through routing, with two Claude accounts: the holds turning unreadable
// while the turn was compressed refuse it 503, as authHeld refuses a
// request then, and the second account is never asked: a hold that can't
// be read is not read as none.
func TestClaudeCompressHoldsUnreadMeanwhileAsksNoOtherAccount(t *testing.T) {
	log := claudeSubscriptionFirstSays(t, firstAnswers)
	u := summarizerOn(t)
	t.Cleanup(func() {
		authHolds.Lock()
		authHolds.stamp = "" // the broken file isn't the next test's
		authHolds.Unlock()
	})
	var breakErr error
	u.mu.Lock()
	u.asked = func() {
		os.MkdirAll(filepath.Dir(authHoldsPath()), 0o700)
		err := os.WriteFile(authHoldsPath(), []byte("{not json"), 0o600)
		authHolds.Lock()
		authHolds.stamp = ""
		authHolds.Unlock()
		u.mu.Lock()
		breakErr = err
		u.mu.Unlock()
	}
	u.mu.Unlock()
	s := New()
	rec := postAt(s, "/v1/messages", fiveLongTurns("claude/claude-sonnet-5"), map[string]string{UserHeader: "bob"})
	u.mu.Lock()
	u.asked = nil
	u.mu.Unlock()
	if breakErr != nil {
		t.Fatal(breakErr)
	}
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "auth-holds.json") || rec.Header().Get("X-Should-Retry") != "false" {
		t.Fatalf("unreadable holds: %d %v %s", rec.Code, rec.Header(), rec.Body.String())
	}
	if runs := runsOf(t, log); runs != "own" { // the version alone, as above
		t.Fatalf("Claude Code ran with the holds unread: %q", runs)
	}
	if tries := turnTries(s); len(tries) != 1 {
		t.Fatalf("%d tries, want the first account's alone: %+v", len(tries), tries)
	}
}

// turnTries is every try of s's routes but the summary's own.
func turnTries(s *Server) []Try {
	var tries []Try
	s.trace.mu.Lock()
	defer s.trace.mu.Unlock()
	for _, r := range s.trace.routes {
		if len(r.Tries) > 0 && r.Tries[0].ID != "probe" {
			tries = append(tries, r.Tries...)
		}
	}
	return tries
}

// Through routing, with two Claude accounts: the first resting after
// authentication_failed while the turn was compressed for it (another
// caller's turn met it) passes the turn on, the caller not held, and the
// second account answers; the first never runs.
func TestClaudeCompressAccountRestingMeanwhileMovesToTheNext(t *testing.T) {
	log := claudeSubscriptionFirstSays(t, firstAnswers)
	u := summarizerOn(t)
	var once sync.Once
	u.mu.Lock()
	u.asked = func() {
		once.Do(func() {
			if err := provider.SetLoginAuthFailed("claude", "me@example.com", time.Now()); err != nil {
				t.Error(err)
			}
		})
	}
	u.mu.Unlock()
	rec := postAt(New(), "/v1/messages", fiveLongTurns("claude/claude-sonnet-5"), map[string]string{UserHeader: "bob"})
	u.mu.Lock()
	u.asked = nil
	u.mu.Unlock()
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "pong") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	// the version asked first (logged "own", as above), then the spare's
	// run alone
	if runs := runsOf(t, log); runs != "own,tok-spare" {
		t.Fatalf("runs %q, want the spare's alone", runs)
	}
}

func TestCompressBudgetRespectsSmallModelWindows(t *testing.T) {
	fresh(t)
	for _, tc := range []struct{ window, want int }{
		{4_000, 0}, {8_000, 0}, {16_000, 0}, {64_000, 43_808}, {200_000, compressInput},
	} {
		if err := provider.Save(provider.Provider{ID: "budget", Key: "k", Chat: "http://127.0.0.1", Models: []string{"m"}, Contexts: map[string]int{"m": tc.window}}); err != nil {
			t.Fatal(err)
		}
		if got := compressBudget("budget/m"); got != tc.want {
			t.Errorf("window %d: budget %d, want %d", tc.window, got, tc.want)
		}
	}
}

// compressApplies leaves the turn as it is with the switch off, with no
// model picked, for a client placing its own cache marks, and for a
// conversation under the threshold.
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

// The tokens a foreign conversation is compressed from are the user's own
// (T-359, settings/compress-foreign): with 50K set, a 60K conversation is
// compressed; with 100K set, the same one is left as it is; unset is 100K,
// as T-358 had it at the constant.
func TestCompressAppliesFromTheUsersThreshold(t *testing.T) {
	fresh(t)
	claudeTUIRuns = true
	t.Cleanup(func() { claudeTUIRuns = false })
	p := provider.Provider{ID: "claude", Account: &provider.Account{Agent: "claude", User: "a"}}
	// convo is a conversation of exactly tokens tokens: the system prompt
	// and a message's text, at the same quarter-of-a-token rule as
	// conversationTokens
	convo := func(tokens int) *Request {
		return &Request{Messages: []Message{{Role: "user", Parts: []Part{{Kind: Text, Text: strings.Repeat("x", tokens*4)}}}}}
	}
	compressOn(t, true, "probe/cheap")
	for _, c := range []struct {
		name string
		from *int
		toks int
		want bool
	}{
		{"50K, a 60K conversation", new(50_000), 60_000, true},
		{"100K, the same conversation", new(100_000), 60_000, false},
		{"the threshold itself", new(60_000), 60_000, true},
		{"one token under the threshold", new(60_001), 60_000, false},
		{"unset, a 100K conversation", nil, 100_000, true},
		{"unset, one token under", nil, 99_999, false},
		{"150K, a 100K conversation", new(150_000), 100_000, false},
		{"0 as a file edited by hand", new(0), 99_999, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := settings.Load()
			s.CompressFrom = c.from
			if err := settings.Save(s); err != nil {
				t.Fatal(err)
			}
			if got := compressApplies(convo(c.toks), p); got != c.want {
				t.Fatalf("compressApplies %v, want %v", got, c.want)
			}
		})
	}
}

// Through routing, a compression's log says whose the conversation was by
// claude-affinity's record (T-370): the account the turn is put back on
// answered it before (its run and session gone), another account did, or
// none is known. Before, each was said to have "began elsewhere", the one
// this account had answered all along too. Whose it was changes only the
// words: the conversation is compressed all the same.
func TestClaudeCompressSaysWhoseConversationItWas(t *testing.T) {
	for _, tc := range []struct {
		name, answered, want string
	}{
		{"this account", "spare@example.com", "this account answered before, with no run or saved session of it found for this turn"},
		{"this account, another case", "Spare@Example.com", "this account answered before, with no run or saved session of it found for this turn"},
		{"another account", "gone@example.com", "last answered by another account"},
		{"no record", "", "with no record of the account that answered it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs := claudeSubscriptionFirstSays(t, firstAnswers)
			u := summarizerOn(t)
			sticks.Lock()
			sticks.m = map[string]stick{}
			sticks.from, sticks.mod = "", time.Time{}
			sticks.Unlock()
			forgetClaudeAffinityForTest()
			t.Cleanup(forgetClaudeAffinityForTest)
			h := http.Header{}
			h.Set("x-claude-code-session-id", "s-370")
			conv := claudeAffinityKey("claude-sonnet-5", h, nil)
			if tc.answered != "" {
				claudeAnswers(conv, "claude-sonnet-5", provider.Provider{ID: "claude", Account: &provider.Account{Agent: "claude", User: tc.answered}})
			}
			logged := keepLog(t)
			s := New()
			t.Cleanup(s.subscription.abortAll)
			rec := postAt(s, "/v1/messages", fiveLongTurns("claude/claude-sonnet-5"), map[string]string{"x-claude-code-session-id": "s-370"})
			if rec.Code != 200 || !strings.Contains(rec.Body.String(), "pong") {
				t.Fatalf("%d %s", rec.Code, rec.Body.String())
			}
			if sent := u.sent(); len(sent) != 1 {
				t.Fatalf("summarizer asked %d times, want 1: whose it was changes only the words", len(sent))
			}
			if strings.EqualFold(tc.answered, "spare@example.com") && !strings.HasSuffix(runsOf(t, runs), "tok-spare") {
				t.Fatalf("runs %q: the turn wasn't put back on the account that answered it", runsOf(t, runs))
			}
			l := logged.String()
			if !strings.Contains(l, "claude: a conversation of ~") || !strings.Contains(l, tc.want) {
				t.Fatalf("the compression's log doesn't say %q:\n%s", tc.want, l)
			}
			if strings.Contains(l, "began elsewhere") {
				t.Fatalf("the log still says the conversation began elsewhere:\n%s", l)
			}
		})
	}
}
