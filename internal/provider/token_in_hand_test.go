package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// codexSavedAccount writes a ChatGPT sign-in into Codex's auth.json and
// saves it in logins.json, as signing in to it does.
func codexSavedAccount(t *testing.T, home, email, accountID, access, refresh string) {
	t.Helper()
	writeFile(t, filepath.Join(home, ".codex", "auth.json"), map[string]any{
		"auth_mode": "chatgpt",
		"tokens": map[string]any{
			"id_token":      fakeJWT(map[string]any{"email": email, "https://api.openai.com/auth": map[string]any{"chatgpt_plan_type": "plus", "chatgpt_account_id": accountID}}),
			"access_token":  access,
			"refresh_token": refresh, "account_id": accountID,
		},
	})
	rememberLogins(true)
}

// holdCodexRefresh stands in for ChatGPT's token endpoint: the first
// refresh asked of it runs during before it is answered, as one that takes
// a while to come back.
type codexRefreshHeld struct {
	sent   []string
	during func()
}

func (h *codexRefreshHeld) asked() string {
	var out string
	for i, s := range h.sent {
		if i > 0 {
			out += ","
		}
		out += s
	}
	return out
}

func holdCodexRefresh(t *testing.T, during func()) *codexRefreshHeld {
	t.Helper()
	h := &codexRefreshHeld{during: during}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		rt := body["refresh_token"]
		h.sent = append(h.sent, rt)
		during := h.during
		h.during = nil
		if during != nil {
			during()
		}
		json.NewEncoder(w).Encode(map[string]any{
			"access_token":  fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Hour).Unix()), "of": rt}),
			"refresh_token": rt + "-2", "expires_in": 3600})
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(CodexTokenURLForTest(srv.URL))
	return h
}

// One account's refresh is a round trip to OpenAI, held here for as long as
// the test likes. A request of another saved account goes with the token
// it has meanwhile: each waited for the lock of the refresh, one for all
// the accounts, before it was routed (#11204).
func TestCodexMainTokenWithTimeLeftWaitsForNoRefresh(t *testing.T) {
	home := signIn(t) // me@example.com, acct-1
	good := fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Hour).Unix()), "of": "good"})
	due := fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Minute).Unix()), "of": "the one refreshed"})
	codexSavedAccount(t, home, "old@example.com", "acct-old", due, "r-old")
	codexSavedAccount(t, home, "other@example.com", "acct-other", good, "r-other")
	codexSavedAccount(t, home, "work@example.com", "acct-work", good, "r-work") // Codex is on work@
	if err := SetLoginOn("codex", "old@example.com", true); err != nil {
		t.Fatal(err)
	}
	type got struct {
		tok string
		id  string
		err error
	}
	out, back := make(chan struct{}), make(chan struct{})
	closed := false
	letGo := func() {
		if !closed {
			closed = true
			close(back)
		}
	}
	defer letGo()
	h := holdCodexRefresh(t, func() { close(out); <-back })
	refreshed := make(chan got, 1)
	go func() {
		tok, id, err := renewSavedLogin(context.Background(), "codex", "old@example.com", false)
		refreshed <- got{tok, id, err}
	}()
	select {
	case <-out:
	case r := <-refreshed:
		t.Fatalf("no refresh was asked for: %+v", r)
	case <-time.After(30 * time.Second):
		t.Fatal("no refresh was asked for in 30s")
	}

	saved := make(chan got, 1)
	go func() {
		tok, id, err := renewSavedLogin(context.Background(), "codex", "other@example.com", false)
		saved <- got{tok, id, err}
	}()
	select {
	case r := <-saved:
		if r.err != nil || r.tok != good || r.id != "acct-other" {
			t.Errorf("the other account's request goes with %q of %q (%v), not its own token", r.tok, r.id, r.err)
		}
	case <-time.After(20 * time.Second):
		t.Error("another account's request waits for this one's refresh")
	}
	letGo()
	r := <-refreshed
	if r.err != nil || r.tok == due || r.tok == "" {
		t.Errorf("the refreshed account's request goes with %q (%v)", r.tok, r.err)
	}
	if h.asked() != "r-old" {
		t.Errorf("refreshes asked with %q, want r-old alone", h.asked())
	}
}

// Codex's own account likewise: a token with time left is taken with no
// lock, so a refresh of it that is out (in this magpie, or another holding
// the lock's file) keeps no request waiting.
func TestCodexMainCodexTokenWithTimeLeftTakesNoLock(t *testing.T) {
	signIn(t)
	done := make(chan struct{})
	codexMu.Lock() // a refresh is out
	defer func() { codexMu.Unlock(); <-done }()
	go func() {
		defer close(done)
		tok, id, err := codexTokenRenewing(context.Background(), codexHome(), "")
		if err != nil || tok == "" || id != "acct-1" {
			t.Errorf("token %q of account %q (%v)", tok, id, err)
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Error("a request with a good token waits for the refresh's lock")
	}
}

// Only a token with time left is taken as it is: one about to run out, one
// asked for afresh and one the backend turned down go through the refresh,
// a kept access token is left to renewSaved, and an account signed out has
// none.
func TestCodexMainTokenInHandIsOnlyAGoodOne(t *testing.T) {
	home := signIn(t)
	good := fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Hour).Unix()), "of": "good"})
	due := fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Minute).Unix()), "of": "due"})
	codexSavedAccount(t, home, "old@example.com", "acct-old", good, "r-old")
	codexSavedAccount(t, home, "work@example.com", "acct-work", good, "r-work") // Codex is on work@
	set := func(change func(l *savedLogin)) {
		t.Helper()
		loginsMu.Lock()
		defer loginsMu.Unlock()
		ls := readLogins()
		for i := range ls {
			if ls[i].User == "old@example.com" {
				change(&ls[i])
			}
		}
		if err := writeLogins(ls); err != nil {
			t.Fatal(err)
		}
	}
	has := func(want bool, what string) {
		t.Helper()
		tok, id, ok := savedTokenInHand("codex", "OLD@example.com")
		if ok != want || ok && (tok != good || id != "acct-old") {
			t.Errorf("%s: %v, account %q, token %q, want %v", what, ok, id, tok, want)
		}
	}
	has(true, "a token with an hour left")
	set(func(l *savedLogin) { l.AccessOnly = true })
	has(false, "an access token kept alone")
	set(func(l *savedLogin) { l.AccessOnly = false })
	has(true, "its own again")
	auth := loginOf(t, readLogins(), "codex", "old@example.com").Auth
	set(func(l *savedLogin) {
		l.Auth = json.RawMessage(strings.Replace(string(l.Auth), good, due, 1))
	})
	has(false, "a token with a minute left")
	set(func(l *savedLogin) { l.Auth = auth })
	has(true, "renewed")

	h := holdCodexRefresh(t, nil)
	access := func() string {
		var a codexAuth
		json.Unmarshal(loginOf(t, readLogins(), "codex", "old@example.com").Auth, &a)
		return a.Tokens.AccessToken
	}
	for _, x := range []struct {
		what  string
		renew func() (string, string, error)
	}{
		{"asked for afresh", func() (string, string, error) {
			return renewSavedLogin(context.Background(), "codex", "old@example.com", true)
		}},
		{"turned down by the backend", func() (string, string, error) {
			return renewSavedLoginFrom(context.Background(), "codex", "old@example.com", access())
		}},
	} {
		before := len(h.sent)
		if _, _, err := x.renew(); err != nil || len(h.sent) == before {
			t.Errorf("%s: not refreshed (%v)", x.what, err)
		}
	}

	if err := ForgetLogin("codex", "old@example.com"); err != nil {
		t.Fatal(err)
	}
	has(false, "signed out")
	// Codex's own now: its auth.json is what renews it
	if _, _, ok := savedTokenInHand("codex", "work@example.com"); ok {
		t.Error("the account Codex is on is served from the saved copy")
	}
}
