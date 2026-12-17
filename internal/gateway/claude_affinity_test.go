package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/testenv"
)

// twoClaudeAccounts signs Claude Code in to a@example.com, with b@example.com added
// in magpie beside it, and puts a Claude Code in PATH that answers as the
// account whose sign-in it reads, from the config directory it runs in,
// reporting a small prompt cache (T-360's conversations are the ones
// affinity does not keep by it).
func twoClaudeAccounts(t *testing.T) (home string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for Claude Code")
	}
	noRests() // a rest an earlier test left must not hold this account (#6717)
	t.Cleanup(noRests)
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	oauth := func(tok string) map[string]any {
		return map[string]any{"claudeAiOauth": map[string]any{"accessToken": tok, "refreshToken": tok + "-refresh",
			"expiresAt": time.Now().Add(8 * time.Hour).UnixMilli(), "subscriptionType": "max"}}
	}
	os.MkdirAll(filepath.Join(home, ".claude"), 0o700)
	os.WriteFile(filepath.Join(home, ".claude", ".credentials.json"), mustJSON(oauth("tok-a")), 0o600)
	os.WriteFile(filepath.Join(home, ".claude.json"), mustJSON(map[string]any{
		"oauthAccount": map[string]any{"emailAddress": "a@example.com", "accountUuid": "u-a"}}), 0o600)
	os.MkdirAll(filepath.Dir(provider.Path()), 0o755)
	saveClaudeLogins(t, oauth, "b@example.com")
	reset := strconv.FormatInt(time.Now().Add(3*time.Hour).Unix(), 10)
	script := `#!/bin/sh
case "$1" in auth) exit 1;; esac
creds="${CLAUDE_CONFIG_DIR:-$HOME/.claude}/.credentials.json"
if [ "$2" = "/usage" ]; then
  echo '{"type":"result","is_error":false,"result":"Current session: 10% used"}'
  exit 0
fi
n=0
while read -r line; do
  case $line in *'"type":"control_request"'*)
    id=$(printf '%s' "$line" | sed 's/.*"request_id":"\([^"]*\)".*/\1/')
    echo '{"type":"control_response","response":{"subtype":"success","request_id":"'$id'"}}'
    continue ;;
  esac
  n=$((n+1))
  tok=$(grep -o 'tok-[a-z]*' "$creds" | head -1)
  echo '{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","rateLimitType":"five_hour","utilization":0.1,"resetsAt":` + reset + `}}'
  echo '{"type":"stream_event","event":{"type":"message_start","message":{"id":"m","model":"claude-opus-5-5","usage":{"input_tokens":5}}}}'
  echo '{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"'$tok' turn '$n'"}}}'
  echo '{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}}'
  echo '{"type":"stream_event","event":{"type":"message_stop"}}'
  echo '{"type":"result","subtype":"success","is_error":false,"result":""}'
done
`
	bin := t.TempDir()
	testenv.Program(t, filepath.Join(bin, "claude"), script)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	provider.ForgetAccounts()
	t.Cleanup(provider.ForgetAccounts)
	p, err := provider.Find("claude")
	if err != nil {
		t.Fatal(err)
	}
	p.Routing = provider.LeastUsed
	if err := provider.Save(*p); err != nil {
		t.Fatal(err)
	}
	// an earlier test's conversation of the same id is no part of this one
	sticks.Lock()
	sticks.m = map[string]stick{}
	sticks.from, sticks.mod = "", time.Time{}
	sticks.Unlock()
	t.Cleanup(forgetClaudeAffinityForTest)
	forgetClaudeAffinityForTest()
	return home
}

// saveClaudeLogins writes logins.json with the given accounts saved beside
// Claude Code's own sign-in.
func saveClaudeLogins(t *testing.T, oauth func(string) map[string]any, users ...string) {
	t.Helper()
	var logins []map[string]any
	for _, user := range users {
		tok := "tok-" + strings.ToLower(user[:1])
		logins = append(logins, map[string]any{
			"agent": "claude", "user": user, "plan": "max", "on": true, "seen": time.Now(), "auth": oauth(tok),
			"profile": map[string]any{"emailAddress": user, "accountUuid": "u-" + strings.ToLower(user[:1])}})
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(provider.Path()), "logins.json"), mustJSON(logins), 0o600); err != nil {
		t.Fatal(err)
	}
}

// forgetClaudeAffinityForTest forgets what this magpie read and answered:
// a restart's memory, the file on disk staying.
func forgetClaudeAffinityForTest() {
	claudeAffinity.Lock()
	claudeAffinity.m, claudeAffinity.from, claudeAffinity.mod = map[string]claudeAffinityEntry{}, "", time.Time{}
	claudeAffinity.Unlock()
}

// restartClaudeAccounts loses what a restart of magpie loses: affinity's sticks and
// the conversations' accounts in memory, the files on disk staying.
func restartClaudeAccounts() {
	sticks.Lock()
	sticks.m = map[string]stick{}
	sticks.from, sticks.mod = "", time.Time{}
	sticks.Unlock()
	forgetClaudeAffinityForTest()
}

// askClaudeAccount is a turn of session s-1, answered by whichever account routing
// sends it to.
func askClaudeAccount(t *testing.T, h http.Handler, s *Server, msgs string) (code int, said string, aff *Affinity) {
	t.Helper()
	return askClaudeSession(t, h, s, "s-1", msgs)
}

// askClaudeSession is a turn of the session id, answered by whichever
// account routing sends it to.
func askClaudeSession(t *testing.T, h http.Handler, s *Server, session, msgs string) (code int, said string, aff *Affinity) {
	t.Helper()
	body := `{"model":"claude/claude-opus-5-5","max_tokens":100,"tools":[{"name":"read","input_schema":{"type":"object"}}],"messages":` + msgs + `}`
	r := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body))
	r.Header.Set("x-claude-code-session-id", session)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	var res struct {
		Content []struct{ Text string } `json:"content"`
	}
	json.Unmarshal(rec.Body.Bytes(), &res)
	if len(res.Content) > 0 {
		said = res.Content[0].Text
	}
	if routes := s.trace.routes; len(routes) > 0 {
		aff = routes[len(routes)-1].Affinity
	}
	return rec.Code, said, aff
}

func accountMsg(role, text string) string {
	return `{"role":"` + role + `","content":` + strconv.Quote(text) + `}`
}

// accountNextTurn is a turn of the conversation that began with hi and went on
// with reply.
func accountNextTurn(reply string) string {
	return `[` + accountMsg("user", "hi") + `,` + accountMsg("assistant", reply) + `,` + accountMsg("user", "and?") + `]`
}

func tokOf(said string) string { tok, _, _ := strings.Cut(said, " turn"); return tok }

// accountKey is what session s-1's turns of the model are kept under.
func accountKey() string {
	h := http.Header{}
	h.Set("x-claude-code-session-id", "s-1")
	return claudeAffinityKey("claude-opus-5-5", h, nil)
}

// A Claude subscription conversation goes back to the account that answered
// it after a restart (T-360): the run and its session are gone, and
// affinity keeps a conversation only by its cache, which a turn too short
// to cache is not. The account is off disk (claude-affinity.json), and what
// routing puts first without it is another account.
func TestClaudeConversationGoesBackToItsAccountAfterARestart(t *testing.T) {
	twoClaudeAccounts(t)
	s := New()
	t.Cleanup(s.subscription.abortAll)
	code, first, aff := askClaudeAccount(t, s.Handler(), s, `[`+accountMsg("user", "hi")+`]`)
	if code != 200 || first == "" {
		t.Fatalf("first turn: %d %q", code, first)
	}
	if aff == nil || aff.Kept {
		t.Fatalf("the first turn's affinity: %+v", aff)
	}
	if _, err := os.Stat(claudeAffinityPath()); err != nil {
		t.Fatalf("the conversation's account isn't kept on disk: %v", err)
	}
	s.subscription.abortAll()
	restartClaudeAccounts()

	// with nothing kept, routing sends the turn to the account the first
	// turn left alone: the record is what keeps it where it was
	next := New()
	t.Cleanup(next.subscription.abortAll)
	code, second, aff := askClaudeAccount(t, next.Handler(), next, accountNextTurn(first))
	if code != 200 {
		t.Fatalf("after the restart: %d %q", code, second)
	}
	if tokOf(second) != tokOf(first) {
		t.Fatalf("after the restart the conversation went from %s to %s", tokOf(first), tokOf(second))
	}
	if aff == nil || !aff.Kept || aff.Why != "account" {
		t.Fatalf("after the restart its affinity: %+v", aff)
	}
}

// An account removed between magpie's runs takes none of the conversation
// with it: the turn after the restart goes by routing to the one left, and
// the record is that account's from then on.
func TestClaudeAccountRemovedGoesOnElsewhere(t *testing.T) {
	home := twoClaudeAccounts(t)
	s := New()
	t.Cleanup(s.subscription.abortAll)
	code, first, _ := askClaudeAccount(t, s.Handler(), s, `[`+accountMsg("user", "hi")+`]`)
	if code != 200 || first == "" {
		t.Fatalf("first turn: %d %q", code, first)
	}
	gone := tokOf(first)
	if gone == "tok-a" {
		// Claude Code's own sign-in, in its own home
		os.Remove(filepath.Join(home, ".claude", ".credentials.json"))
		os.Remove(filepath.Join(home, ".claude.json"))
	} else {
		saveClaudeLogins(t, func(tok string) map[string]any {
			return map[string]any{"claudeAiOauth": map[string]any{"accessToken": tok, "refreshToken": tok + "-refresh",
				"expiresAt": time.Now().Add(8 * time.Hour).UnixMilli(), "subscriptionType": "max"}}
		})
	}
	s.subscription.abortAll()
	provider.ForgetAccounts()
	restartClaudeAccounts()

	next := New()
	t.Cleanup(next.subscription.abortAll)
	code, second, _ := askClaudeAccount(t, next.Handler(), next, accountNextTurn(first))
	if code != 200 {
		t.Fatalf("the turn after the account was removed: %d %q", code, second)
	}
	if tokOf(second) == gone {
		t.Fatalf("the removed account %s answered again: %q", gone, second)
	}
	e, ok := claudeAnswered(accountKey())
	want := map[string]string{"tok-a": "a@example.com", "tok-b": "b@example.com"}[tokOf(second)]
	if !ok || e.Account != want {
		t.Fatalf("the record after the account was removed: %+v (kept %v), answered by %s", e, ok, tokOf(second))
	}
}

// What is kept on disk is bounded: only the latest conversations, and none
// older than a conversation's account is remembered.
func TestClaudeAffinityFileBounded(t *testing.T) {
	fresh(t)
	t.Cleanup(forgetClaudeAffinityForTest)
	forgetClaudeAffinityForTest()
	now := time.Now()
	claudeAffinity.Lock()
	for i := range claudeAffinityKept + 50 {
		claudeAffinity.m[strconv.Itoa(i)] = claudeAffinityEntry{Provider: "claude", Account: "a@example.com", At: now.Add(-time.Duration(i) * time.Second)}
	}
	claudeAffinity.m["old"] = claudeAffinityEntry{Provider: "claude", Account: "a@example.com", At: now.Add(-claudeAffinityKeep - time.Minute)}
	claudeAffinity.Unlock()
	saveClaudeAffinity()
	forgetClaudeAffinityForTest()
	if _, ok := claudeAnswered("old"); ok {
		t.Fatal("an account older than the record is kept was read back")
	}
	if _, ok := claudeAnswered("0"); !ok {
		t.Fatal("the latest conversation's account wasn't read back")
	}
	if _, ok := claudeAnswered(strconv.Itoa(claudeAffinityKept + 40)); ok {
		t.Fatalf("the file kept more than the latest %d", claudeAffinityKept)
	}
}

// What the file keeps is the conversation's id and the account that
// answered it, and nothing of the conversation, for this user alone to read.
func TestClaudeAffinityFileHoldsNoConversation(t *testing.T) {
	twoClaudeAccounts(t)
	s := New()
	t.Cleanup(s.subscription.abortAll)
	if code, said, _ := askClaudeAccount(t, s.Handler(), s, `[`+accountMsg("user", "a word of the user's own")+`]`); code != 200 || said == "" {
		t.Fatalf("first turn: %d %q", code, said)
	}
	fi, err := os.Stat(claudeAffinityPath())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("claude-affinity.json mode %v, want 0600", fi.Mode().Perm())
	}
	data, err := os.ReadFile(claudeAffinityPath())
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]claudeAffinityEntry
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatalf("the file doesn't parse: %v (%s)", err, data)
	}
	e, ok := saved[accountKey()]
	if !ok || e.Provider != "claude" || e.Account == "" || e.At.IsZero() {
		t.Fatalf("the conversation's account: %+v (%s)", saved, data)
	}
	if strings.Contains(string(data), "a word of the user") {
		t.Fatalf("the conversation's words are in the file: %s", data)
	}
}

// Stays: Off is the user's: a restart's turn goes by routing as any new one
// does, though the conversation's account is kept to be read again under
// another Stays.
func TestClaudeAffinityKeepsTheUsersStays(t *testing.T) {
	twoClaudeAccounts(t)
	p, err := provider.Find("claude")
	if err != nil {
		t.Fatal(err)
	}
	p.Affinity = provider.AffinityOff
	if err := provider.Save(*p); err != nil {
		t.Fatal(err)
	}
	s := New()
	t.Cleanup(s.subscription.abortAll)
	code, first, _ := askClaudeAccount(t, s.Handler(), s, `[`+accountMsg("user", "hi")+`]`)
	if code != 200 || first == "" {
		t.Fatalf("first turn: %d %q", code, first)
	}
	s.subscription.abortAll()
	restartClaudeAccounts()
	next := New()
	t.Cleanup(next.subscription.abortAll)
	code, second, aff := askClaudeAccount(t, next.Handler(), next, accountNextTurn(first))
	if code != 200 {
		t.Fatalf("after the restart: %d %q", code, second)
	}
	if tokOf(second) == tokOf(first) {
		t.Fatalf("Stays: Off kept the conversation on %s: %+v", tokOf(first), aff)
	}
}

// An answer is written to claude-affinity.json behind it, once in a while:
// a Claude subscription answered every few seconds wrote and renamed the
// file on each answer. The gateway's end writes what is waiting, as does a
// moment later by itself.
func TestClaudeAffinityWrittenBehind(t *testing.T) {
	fresh(t)
	was := claudeAffinityFlushAfter
	claudeAffinityFlushAfter = 2 * time.Second // as outside a test binary
	t.Cleanup(func() {
		flushClaudeAffinity()
		claudeAffinityFlushAfter = was
		forgetClaudeAffinityForTest()
	})
	forgetClaudeAffinityForTest()
	os.Remove(claudeAffinityPath())
	p := provider.Provider{ID: "claude", Account: &provider.Account{Agent: "claude", User: "a@example.com"}}
	for i := range 200 {
		claudeAnswers(strconv.Itoa(i), "claude-opus-5-5", p)
	}
	if _, err := os.Stat(claudeAffinityPath()); err == nil {
		t.Fatal("claude-affinity.json written on an answer")
	}
	if _, ok := claudeAnswered("199"); !ok {
		t.Fatal("the last answer isn't known in memory")
	}
	flushClaudeAffinity() // as the gateway ends
	b, err := os.ReadFile(claudeAffinityPath())
	if err != nil {
		t.Fatalf("not written as the gateway ends: %v", err)
	}
	var saved map[string]claudeAffinityEntry
	if err := json.Unmarshal(b, &saved); err != nil || len(saved) != 200 {
		t.Fatalf("written %d conversations (%v), want 200", len(saved), err)
	}

	// and by itself, a moment later
	claudeAffinityFlushAfter = 10 * time.Millisecond
	os.Remove(claudeAffinityPath())
	claudeAnswers("late", "claude-opus-5-5", p)
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if b, err := os.ReadFile(claudeAffinityPath()); err == nil && json.Unmarshal(b, &saved) == nil && saved["late"].Account != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("an answer never written")
		}
	}
}

// The record in memory is bounded too: an answer past the latest
// conversations drops the expired, then the oldest, rather than growing for
// as long as magpie runs.
func TestClaudeAffinityBoundedInMemory(t *testing.T) {
	fresh(t)
	t.Cleanup(forgetClaudeAffinityForTest)
	forgetClaudeAffinityForTest()
	now := time.Now()
	claudeAffinity.Lock()
	for i := range claudeAffinityKept {
		claudeAffinity.m[strconv.Itoa(i)] = claudeAffinityEntry{Provider: "claude", Account: "a@example.com", At: now.Add(-time.Duration(i+1) * time.Second)}
	}
	claudeAffinity.m["expired"] = claudeAffinityEntry{Provider: "claude", Account: "a@example.com", At: now.Add(-claudeAffinityKeep - time.Minute)}
	claudeAffinity.Unlock()
	p := provider.Provider{ID: "claude", Account: &provider.Account{Agent: "claude", User: "a@example.com"}}
	claudeAnswers("new", "claude-opus-5-5", p)
	claudeAnswers("newer", "claude-opus-5-5", p)
	claudeAffinity.Lock()
	n := len(claudeAffinity.m)
	_, expired := claudeAffinity.m["expired"]
	_, oldest := claudeAffinity.m[strconv.Itoa(claudeAffinityKept-1)]
	_, newest := claudeAffinity.m["newer"]
	claudeAffinity.Unlock()
	switch {
	case expired:
		t.Error("an expired conversation is still held in memory")
	case !newest:
		t.Error("the newest answer isn't held")
	case n != claudeAffinityKept:
		t.Errorf("%d conversations held, want %d", n, claudeAffinityKept)
	case oldest:
		t.Error("the oldest conversation wasn't dropped for the newest")
	}
}

// A conversation claude-affinity puts back after a restart is one that was
// already running where it goes, as one affinity keeps by its cache is: the
// caps of conversations at once don't hold it (T-346 holds the ones
// beginning, and affinity-kept conversations already go past it after a
// restart). A conversation beginning afterwards is held to them as ever.
func TestClaudeAffinityPutsBackConversationsTheCapsDontHold(t *testing.T) {
	twoClaudeAccounts(t)
	if err := provider.SetRouting("claude", provider.Ordered); err != nil {
		t.Fatal(err)
	}
	s := New()
	t.Cleanup(s.subscription.abortAll)
	// two conversations, both answered on the first account
	code, first, _ := askClaudeSession(t, s.Handler(), s, "s-1", `[`+accountMsg("user", "one")+`]`)
	if code != 200 || first == "" {
		t.Fatalf("the first conversation: %d %q", code, first)
	}
	code, second, _ := askClaudeSession(t, s.Handler(), s, "s-2", `[`+accountMsg("user", "two")+`]`)
	if code != 200 || second == "" {
		t.Fatalf("the second conversation: %d %q", code, second)
	}
	if tokOf(second) != tokOf(first) {
		t.Fatalf("the two conversations began on different accounts: %s and %s", tokOf(first), tokOf(second))
	}
	// the restart, under a cap of one conversation an account, and routing
	// that would put the next new one elsewhere anyway
	hardSessions(t, new(1))
	if err := provider.SetRouting("claude", provider.LeastUsed); err != nil {
		t.Fatal(err)
	}
	s.subscription.abortAll()
	restartClaudeAccounts()
	next := New()
	t.Cleanup(next.subscription.abortAll)
	code, again, aff := askClaudeSession(t, next.Handler(), next, "s-1", accountNextTurn(first))
	if code != 200 || tokOf(again) != tokOf(first) {
		t.Fatalf("the first conversation after the restart: %d %q, want %s: %+v", code, again, tokOf(first), aff)
	}
	// the other restored conversation goes back there too, as one kept by
	// its cache would
	code, other, aff := askClaudeSession(t, next.Handler(), next, "s-2", accountNextTurn(second))
	if code != 200 || tokOf(other) != tokOf(first) {
		t.Fatalf("the second conversation after the restart: %d %q, want %s: %+v", code, other, tokOf(first), aff)
	}
	// a conversation beginning now is held to the cap: the account runs
	// those two, so it starts on the other
	code, started, aff := askClaudeSession(t, next.Handler(), next, "s-3", `[`+accountMsg("user", "three")+`]`)
	if code != 200 {
		t.Fatalf("a new conversation under the cap: %d %q", code, started)
	}
	if tokOf(started) == tokOf(first) {
		t.Fatalf("a new conversation started on the account at its cap: %+v", aff)
	}
}

// A planned order shorter than the candidates doesn't lose the account a
// Claude conversation is kept on (T-360 / T-375 review).
func TestClaudeStaysWithAShortPlannedOrder(t *testing.T) {
	conv := "t-review-short-order"
	claudeAffinity.Lock()
	claudeAffinity.m[conv] = claudeAffinityEntry{Provider: "claude", Account: "b@example.com", At: time.Now()}
	claudeAffinity.Unlock()
	t.Cleanup(func() {
		claudeAffinity.Lock()
		delete(claudeAffinity.m, conv)
		claudeAffinity.Unlock()
	})
	a := provider.Provider{ID: "claude", Account: &provider.Account{Agent: "claude", User: "a@example.com"}}
	b := provider.Provider{ID: "claude", Account: &provider.Account{Agent: "claude", User: "b@example.com"}}
	cs := []candidate{{p: a, model: "claude-opus-5-5"}, {p: b, model: "claude-opus-5-5"}}
	out, _, moved := claudeStays(conv, cs, planned{})
	if !moved || out[0].p.Account.User != "b@example.com" {
		t.Fatalf("kept account not put first: moved %v, first %v", moved, out[0].p.Account.User)
	}
}
