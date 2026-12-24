package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// PaulT on Discord: Codex 0.17x names the turn's model and tier in
// x-codex-routing-hint (codex-rs core/src/client.rs
// build_routing_hint_header) on every turn to the ChatGPT backend; magpie
// passed Codex's own on as it came, naming a tier magpie had changed on the
// way, and sent none at all on a turn of a Codex that reaches magpie as its
// own provider. Every turn to the backend now says the model and tier its
// body goes at, and none for the guardian's reviews, as Codex.
func TestCodexMainCodexRoutingHintSaysWhatGoes(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	heard := metaBackend(t)
	s := New()
	ask := func(path, auth, body string, h http.Header) http.Header {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+auth)
		req.Header.Set("User-Agent", "codex_cli_rs/0.173.0 (Mac OS 26.6.0; arm64) kitty")
		req.Header.Set("originator", "codex_cli_rs")
		if path != "/v1/responses" {
			req.Header.Set("chatgpt-account-id", "acct-1")
		}
		for k, vs := range h {
			req.Header[k] = vs
		}
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "pong") {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		got, _ := heard.last(t)
		return got
	}
	// a Codex turn through magpie's account: its stale hint replaced by the
	// tier the body goes at
	h := ask("/v1/responses", TokenFor("codex"), `{"model":"codex/gpt-5.5","stream":true,"service_tier":"priority","input":"ping"}`,
		http.Header{"X-Codex-Routing-Hint": {"model=gpt-5.5;tier=ultrafast"}})
	if got := h.Get("X-Codex-Routing-Hint"); got != "model=gpt-5.5;tier=priority" {
		t.Errorf("through magpie's account: hint %q", got)
	}
	// no tier asked: the hint names the model alone, whatever came
	h = ask("/v1/responses", TokenFor("codex"), `{"model":"codex/gpt-5.5","stream":true,"input":"ping"}`,
		http.Header{"X-Codex-Routing-Hint": {"model=gpt-5.5;tier=ultrafast"}})
	if got := h.Get("X-Codex-Routing-Hint"); got != "model=gpt-5.5" {
		t.Errorf("no tier: hint %q", got)
	}
	// Codex's own sign-in relayed: the hint says what the body goes at
	h = ask(CodexPath+"/responses", "chatgpt-token", `{"model":"gpt-5.5","stream":true,"service_tier":"priority","input":"ping"}`,
		http.Header{"X-Codex-Routing-Hint": {"model=gpt-5.5;tier=ultrafast"}})
	if got := h.Get("X-Codex-Routing-Hint"); got != "model=gpt-5.5;tier=priority" {
		t.Errorf("Codex's own sign-in: hint %q", got)
	}
	// the guardian's review: none, whatever came
	h = ask(CodexPath+"/responses", "chatgpt-token", `{"model":"gpt-5.5","stream":true,"service_tier":"priority","input":"ping"}`,
		http.Header{"X-Codex-Routing-Hint": {"model=gpt-5.5;tier=priority"}, "X-Codex-Guardian": {"reviewer"}})
	if got := h.Get("X-Codex-Routing-Hint"); got != "" {
		t.Errorf("guardian's review: hint %q, want none", got)
	}
}
