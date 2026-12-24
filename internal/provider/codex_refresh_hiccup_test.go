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
func TestCodexRefreshRefusedOnlyByCodexRule(t *testing.T) {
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
func TestSavedCodexRefreshHiccupKeepsTheSignIn(t *testing.T) {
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
