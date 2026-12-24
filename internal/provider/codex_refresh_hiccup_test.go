package provider

// A ChatGPT refresh that didn't go through is a signed-out account only
// when OpenAI refused it by Codex's own rule (AAAblwzw on X: magpie kept
// calling an account signed out whose exported JSON refreshed fine
// elsewhere). Every token server here is a fake; nothing reaches OpenAI.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// codexTokenServer is a fake OpenAI token endpoint: it answers with
// status and body while status isn't 200, and with a new access token
// (and a rotated refresh token) otherwise. sent is the refresh tokens
// it was asked with.
type codexTokenServer struct {
	mu     sync.Mutex
	status int
	body   string
	sent   []string
	n      int
}

func (s *codexTokenServer) set(status int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status, s.body = status, body
}

func (s *codexTokenServer) asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sent...)
}

func startCodexTokenServer(t *testing.T) *codexTokenServer {
	t.Helper()
	s := &codexTokenServer{status: http.StatusOK}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.sent = append(s.sent, body["refresh_token"])
		if s.status != http.StatusOK {
			w.WriteHeader(s.status)
			w.Write([]byte(s.body))
			return
		}
		s.n++
		json.NewEncoder(w).Encode(map[string]any{
			"access_token":  fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Hour).Unix()), "n": s.n, "rt": body["refresh_token"]}),
			"refresh_token": body["refresh_token"] + "-2"})
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(CodexTokenURLForTest(srv.URL))
	return s
}

// Codex's rule (codex-rs login/src/auth/manager.rs
// request_chatgpt_token_refresh): refused for good on a 400 invalid_grant,
// the three refresh_token_* codes, or a 401 with OpenAI's code; anything
// else is a refresh to try again, the sign-in kept.
func TestCodexMainCodexRefreshRefusedOnlyByCodexRule(t *testing.T) {
	isolate(t)
	s := startCodexTokenServer(t)
	for _, c := range []struct {
		status  int
		body    string
		refused bool
	}{
		{400, `{"error":"invalid_grant","error_description":"Invalid refresh token"}`, true},
		{401, `{"error":{"message":"Your refresh token has expired.","type":"invalid_request_error","code":"refresh_token_expired"}}`, true},
		{401, `{"error":{"code":"refresh_token_reused"}}`, true},
		{400, `{"error":{"code":"refresh_token_invalidated"}}`, true},
		{401, `{"error":"invalid_client"}`, true},
		// not the sign-in: a request OpenAI had a problem with, a proxy's
		// page, a bot check, a rate limit, an outage
		{400, `{"error":"invalid_request","error_description":"Missing parameter"}`, false},
		{400, ``, false},
		{400, `<html><body>Bad Request</body></html>`, false},
		{401, `<html><body>Proxy Authentication Required</body></html>`, false},
		{403, `{"error":"invalid_grant"}`, false},
		{429, `{"error":{"code":"rate_limit_exceeded"}}`, false},
		{503, `upstream connect error`, false},
	} {
		s.set(c.status, c.body)
		raw := map[string]any{"tokens": map[string]any{"access_token": "a", "refresh_token": "r"}}
		_, err := codexRefresh(context.Background(), raw, codexRefreshExpiry)
		if err == nil {
			t.Fatalf("%d %s: no error", c.status, c.body)
		}
		if got := errors.As(err, new(refreshRefused)); got != c.refused {
			t.Errorf("%d %s: refused %v, want %v (%v)", c.status, c.body, got, c.refused, err)
		}
		if got := errors.As(err, new(codexRefreshGoneError)); got != c.refused {
			t.Errorf("%d %s: gone for good %v, want %v", c.status, c.body, got, c.refused)
		}
		if toks := raw["tokens"].(map[string]any); toks["refresh_token"] != "r" || toks["access_token"] != "a" {
			t.Errorf("%d %s: tokens changed on a failed refresh: %v", c.status, c.body, toks)
		}
	}
}

// A saved account whose refresh OpenAI answered with a 400 that isn't
// invalid_grant, or a proxy's 401 page, is not signed out: its row says
// nothing, and the next refresh, the token kept, goes through.
func TestCodexMainSavedCodexRefreshHiccupKeepsTheSignIn(t *testing.T) {
	home := signIn(t)
	soon := fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Minute).Unix()), "who": "old"})
	codexSavedAccount(t, home, "old@example.com", "acct-old", soon, "r-old")
	codexSavedAccount(t, home, "work@example.com", "acct-work", fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Hour).Unix())}), "r-work")
	if err := SetLoginOn("codex", "old@example.com", true); err != nil {
		t.Fatal(err)
	}
	s := startCodexTokenServer(t)
	for _, c := range []struct {
		status int
		body   string
	}{
		{400, `{"error":"invalid_request","error_description":"Missing parameter"}`},
		{401, `<html><body>Proxy Authentication Required</body></html>`},
		{503, `upstream connect error`},
	} {
		s.set(c.status, c.body)
		if _, _, err := renewSavedLogin(context.Background(), "codex", "old@example.com", true); err == nil {
			t.Fatalf("%d: no error", c.status)
		}
		for _, l := range readLogins() {
			if l.Agent == "codex" && l.User == "old@example.com" && l.Lapsed != "" {
				t.Fatalf("%d: the account was marked lapsed: %q", c.status, l.Lapsed)
			}
		}
	}
	s.set(http.StatusOK, "")
	if _, _, err := renewSavedLogin(context.Background(), "codex", "old@example.com", true); err != nil {
		t.Fatalf("the next refresh: %v", err)
	}
	for _, l := range readLogins() {
		if l.Agent == "codex" && l.User == "old@example.com" && l.Lapsed != "" {
			t.Fatalf("the account was marked lapsed after a refresh went through: %q", l.Lapsed)
		}
	}
}

// A 401 token_revoked whose refresh got no answer, or a 5xx, leaves the
// account unmarked, so the gateway keeps asking OpenAI, and the next 401
// refreshes it. Only a refresh refused marks it.
func TestCodexMainRevokedCodexRefreshHiccupLeavesItUnmarked(t *testing.T) {
	sent := fakeJWT(map[string]any{"exp": float64(time.Now().Add(240 * time.Hour).Unix()), "who": "old"})
	savedCodexAccount(t, sent)
	p, err := Find("codex")
	if err != nil {
		t.Fatal(err)
	}
	also := p.AlsoOn()
	if len(also) != 1 || also[0].Account.User != "old@example.com" {
		t.Fatalf("not the saved account: %+v", also)
	}
	a := also[0].Account
	s := startCodexTokenServer(t)
	ctx := context.Background()

	s.set(http.StatusServiceUnavailable, `upstream connect error`)
	NoteRevokedSignIn(ctx, a, revokedReq(t, sent))
	if why, ok := RevokedSignIn(a, revokedReq(t, sent)); ok {
		t.Fatalf("its refresh unanswered, the account is marked: %q", why)
	}
	if l := savedCodexLogin(t, "old@example.com"); l.Lapsed != "" || l.Refused != "" {
		t.Fatalf("its refresh unanswered, said signed out: %+v", l)
	}

	s.set(http.StatusOK, "")
	NoteRevokedSignIn(ctx, a, revokedReq(t, sent))
	if _, ok := RevokedSignIn(a, revokedReq(t, sent)); ok {
		t.Fatal("refreshed, still marked")
	}
	fresh, err := a.token(ctx)
	if err != nil || fresh == sent {
		t.Fatalf("the next request goes with %q (%v)", fresh, err)
	}
	if got := strings.Join(s.asked(), ","); got != "r-old,r-old" {
		t.Fatalf("refreshed with %s", got)
	}
	// a second 401 for the token sent before the refresh: renewed since,
	// nothing refreshed again
	NoteRevokedSignIn(ctx, a, revokedReq(t, sent))
	if got := len(s.asked()); got != 2 {
		t.Fatalf("refreshed again for a token renewed already: %v", s.asked())
	}

	s.set(400, `{"error":"invalid_grant"}`)
	NoteRevokedSignIn(ctx, a, revokedReq(t, fresh))
	if _, ok := RevokedSignIn(a, revokedReq(t, fresh)); !ok {
		t.Fatal("its refresh refused, the account isn't marked")
	}
}

// Codex's own sign-in answered 401 token_revoked is refreshed where Codex
// keeps it before it is marked, as Codex does on a 401: magpie marked it
// without a refresh, and passed over it till its access token ran out.
func TestCodexMainRevokedCodexOwnSignInRefreshedFirst(t *testing.T) {
	home := signIn(t)
	resetRevoked()
	t.Cleanup(resetRevoked)
	s := startCodexTokenServer(t)
	p, err := Find("codex")
	if err != nil {
		t.Fatal(err)
	}
	a := p.Account
	readAuth := func() codexAuth {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(home, ".codex", "auth.json"))
		if err != nil {
			t.Fatal(err)
		}
		var live codexAuth
		if err := json.Unmarshal(b, &live); err != nil {
			t.Fatal(err)
		}
		return live
	}
	live := readAuth()
	sent := live.Tokens.AccessToken

	NoteRevokedSignIn(context.Background(), a, revokedReq(t, sent))
	if _, ok := RevokedSignIn(a, revokedReq(t, sent)); ok {
		t.Fatal("marked with no refresh tried")
	}
	live = readAuth()
	if live.Tokens.AccessToken == sent || live.Tokens.RefreshToken != "r-2" {
		t.Fatalf("Codex's sign-in after the refresh: %+v", live.Tokens)
	}
	if got := strings.Join(s.asked(), ","); got != "r" {
		t.Fatalf("refreshed with %s", got)
	}

	s.set(401, `{"error":{"code":"refresh_token_invalidated"}}`)
	NoteRevokedSignIn(context.Background(), a, revokedReq(t, live.Tokens.AccessToken))
	if _, ok := RevokedSignIn(a, revokedReq(t, live.Tokens.AccessToken)); !ok {
		t.Fatal("its refresh refused, Codex's sign-in isn't marked")
	}
}

// savedCodexLogin is the saved ChatGPT account user as the gateway keeps it.
func savedCodexLogin(t *testing.T, user string) savedLogin {
	t.Helper()
	for _, l := range readLogins() {
		if l.Agent == "codex" && l.User == user {
			return l
		}
	}
	t.Fatalf("%s isn't saved", user)
	return savedLogin{}
}
