package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/magpie/internal/provider"
)

// The reporter's turn (2026-12-23): the tester's tool reads a reply's usage
// with reasoning_tokens 0 for gpt-6.2-sol at xhigh and calls the effort not
// applied. The backend's own reply says what it applied in its reasoning
// object (magpie #10878: persistent went as disabled), with its service
// tier, and the reply the client gets must carry both: a Codex account's
// one-body Responses request now relays streamed and gathers the backend's
// reply (gathers, main's 899fd170a9), and a translated reply writes the
// echo back too (TestResponsesStreamKeepsUpstreamReasoningEcho,
// TestTranslatedReplyWithoutEchoHasNoReasoningField).
func TestCodexWholeReplyKeepsUpstreamReasoningEcho(t *testing.T) {
	codexSignedIn(t)
	const echo = `{"effort":"xhigh","summary":"auto","context":"all_turns","mode":"standard"}`
	models := `{"models":[{"slug":"gpt-6.2-sol","display_name":"GPT-6.2-Sol","visibility":"list","priority":1,` +
		`"supported_reasoning_levels":[{"effort":"low","description":""},{"effort":"medium","description":""},{"effort":"high","description":""},{"effort":"xhigh","description":""},{"effort":"max","description":""}],` +
		`"default_reasoning_level":"medium","input_modalities":["text"],"context_window":272000,"max_context_window":1050000,"supported_in_api":true}]}`
	var mu sync.Mutex
	var sent string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			io.WriteString(w, models)
			return
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		sent = string(b)
		mu.Unlock()
		w.Header()["Content-Type"] = nil // as the ChatGPT backend sends it
		io.WriteString(w, sse(
			`data: {"type":"response.created","response":{"id":"resp_1","model":"gpt-6.2-sol"}}`,
			`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}}`,
			`data: {"type":"response.output_text.delta","output_index":0,"delta":"1591"}`,
			`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"1591","annotations":[]}]}}`,
			`data: {"type":"response.completed","response":{"id":"resp_1","model":"gpt-6.2-sol","status":"completed","reasoning":`+echo+`,`+
				`"service_tier":"default","output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"1591","annotations":[]}]}],`+
				`"usage":{"input_tokens":72,"output_tokens":6,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":78}}}`))
	}))
	t.Cleanup(up.Close)
	was := provider.CodexBase
	provider.CodexBase = up.URL + "/backend-api/codex"
	t.Cleanup(func() { provider.CodexBase = was })
	p, err := provider.Find("codex")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	provider.ForgetAccounts()

	// the reporter's body
	body := `{"instructions":"You are a concise coding assistant.","input":[{"role":"user","content":"Compute 37 * 43 and reply with just the integer."}],` +
		`"tools":[{"type":"function","name":"exec_cmd","description":"Execute a shell command in workspace","parameters":{"type":"object","properties":{"cmd":{"type":"string"},"workdir":{"type":"string"}},"required":["cmd"]}}],` +
		`"reasoning":{"effort":"xhigh"},"store":false,"model":"gpt-6.2-sol"}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "codex_cli_rs/0.98.0")
	New().Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Reasoning   json.RawMessage `json:"reasoning"`
		ServiceTier string          `json:"service_tier"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("reply: %v: %s", err, rec.Body.String())
	}
	if len(got.Reasoning) == 0 {
		t.Errorf("reply has no reasoning echo: %s", rec.Body.String())
	} else {
		sameJSON(t, got.Reasoning, echo)
	}
	if got.ServiceTier != "default" {
		t.Errorf("reply service_tier = %q, want default\nreply: %s", got.ServiceTier, rec.Body.String())
	}
	// and the upstream was asked at the effort the client asked
	var q struct {
		Reasoning struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
	}
	mu.Lock()
	gotSent := sent
	mu.Unlock()
	if err := json.Unmarshal([]byte(gotSent), &q); err != nil {
		t.Fatalf("upstream body: %v: %s", err, gotSent)
	}
	if q.Reasoning.Effort != "xhigh" {
		t.Errorf("upstream asked at effort %q; want xhigh", q.Reasoning.Effort)
	}
}

// The translated stream's response.completed carries the same echo.
func TestResponsesStreamKeepsUpstreamReasoningEcho(t *testing.T) {
	rec := httptest.NewRecorder()
	enc := &responsesEncoder{w: newSSEWriter(rec), model: "gpt-6.2-sol"}
	enc.event(Event{Kind: KStart, MsgID: "resp_1", Model: "gpt-6.2-sol"})
	enc.event(Event{Kind: KText, Text: "1591"})
	enc.event(Event{Kind: KStop, Stop: "stop"})
	enc.event(Event{Kind: KUsage, Usage: Usage{Input: 72, Output: 6},
		Reasoning: json.RawMessage(`{"effort":"xhigh","context":"all_turns"}`), ServiceTier: "priority"})
	enc.finish()
	var done map[string]any
	sc := bufio.NewScanner(strings.NewReader(rec.Body.String()))
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(data), &ev) != nil || ev["type"] != "response.completed" {
			continue
		}
		done, _ = ev["response"].(map[string]any)
	}
	if done == nil {
		t.Fatalf("no response.completed in:\n%s", rec.Body.String())
	}
	if r, _ := done["reasoning"].(map[string]any); r["effort"] != "xhigh" || r["context"] != "all_turns" {
		t.Errorf("response.completed reasoning = %v, want the echo", done["reasoning"])
	}
	if done["service_tier"] != "priority" {
		t.Errorf("response.completed service_tier = %v, want priority", done["service_tier"])
	}
}

// A reply whose upstream names no reasoning object of its own carries no
// reasoning or service_tier field: null, a string, or a non-object says
// nothing about the effort applied, and a reply never makes one up. The
// decoder keeps the last non-empty echo any event carried, so a relay that
// cuts the response object its completed event repeats keeps the one its
// response.created gave.
func TestTranslatedReplyWithoutEchoHasNoReasoningField(t *testing.T) {
	for _, c := range []struct {
		lines    []string
		want     string
		wantTier string
	}{
		{[]string{`{"type":"response.completed","response":{"id":"r","status":"completed","reasoning":{"effort":"max","summary":"detailed","context":"all_turns","mode":"standard"},"service_tier":"default"}}`},
			`{"effort":"max","summary":"detailed","context":"all_turns","mode":"standard"}`, "default"},
		{[]string{`{"type":"response.completed","response":{"id":"r","status":"completed","reasoning":null,"service_tier":null}}`}, "", ""},
		{[]string{`{"type":"response.completed","response":{"id":"r","status":"completed","reasoning":"xhigh"}}`}, "", ""},
		{[]string{`{"type":"response.completed","response":{"id":"r","status":"completed"}}`}, "", ""},
		{[]string{
			`{"type":"response.created","response":{"id":"r","reasoning":{"effort":"xhigh","context":"all_turns"},"service_tier":"priority"}}`,
			`{"type":"response.completed","response":{"id":"r","status":"completed","usage":{"input_tokens":72,"output_tokens":6}}}`,
		}, `{"effort":"xhigh","context":"all_turns"}`, "priority"},
		{[]string{
			`{"type":"response.created","response":{"id":"r","reasoning":{"effort":"low"},"service_tier":"priority"}}`,
			`{"type":"response.completed","response":{"id":"r","status":"completed","reasoning":{"effort":"xhigh"},"service_tier":"default"}}`,
		}, `{"effort":"xhigh"}`, "default"},
	} {
		var d responsesDecoder
		var got Event
		for _, line := range c.lines {
			if err := d.decode(line, func(ev Event) {
				if ev.Kind == KUsage {
					got = ev
				}
			}); err != nil {
				t.Fatal(err)
			}
		}
		if string(got.Reasoning) != c.want || got.ServiceTier != c.wantTier {
			t.Errorf("lines %v: event reasoning %s tier %q; want %s, %q", c.lines, got.Reasoning, got.ServiceTier, c.want, c.wantTier)
		}
	}
	// no echo: the reply has neither field; one: both come back
	plain := renderResponses(Result{ID: "resp_1", Parts: []Part{{Kind: Text, Text: "1591"}}}, "gpt-6.2-sol", nil)
	var m map[string]json.RawMessage
	if err := json.Unmarshal(plain, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["reasoning"]; ok {
		t.Errorf("a reply with no echo has a reasoning field: %s", plain)
	}
	if _, ok := m["service_tier"]; ok {
		t.Errorf("a reply with no echo has a service_tier field: %s", plain)
	}
	with := renderResponses(Result{ID: "resp_1", Parts: []Part{{Kind: Text, Text: "1591"}},
		Reasoning: json.RawMessage(`{"effort":"xhigh"}`), ServiceTier: "default"}, "gpt-6.2-sol", nil)
	m = nil
	if err := json.Unmarshal(with, &m); err != nil {
		t.Fatal(err)
	}
	if string(m["reasoning"]) != `{"effort":"xhigh"}` || string(m["service_tier"]) != `"default"` {
		t.Errorf("reply with an echo = %s, want both fields", with)
	}
}

// The streamed reply leaves both fields out when the upstream named none,
// and its response.incomplete carries them as response.completed does.
func TestResponsesStreamWithoutEchoAndIncomplete(t *testing.T) {
	done := func(t *testing.T, stop string, usage Event) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		enc := &responsesEncoder{w: newSSEWriter(rec), model: "gpt-6.2-sol"}
		enc.event(Event{Kind: KStart, MsgID: "resp_1", Model: "gpt-6.2-sol"})
		enc.event(Event{Kind: KText, Text: "1591"})
		enc.event(Event{Kind: KStop, Stop: stop})
		usage.Kind = KUsage
		enc.event(usage)
		enc.finish()
		var response map[string]any
		sc := bufio.NewScanner(strings.NewReader(rec.Body.String()))
		for sc.Scan() {
			data, ok := strings.CutPrefix(sc.Text(), "data: ")
			if !ok {
				continue
			}
			var ev map[string]any
			if json.Unmarshal([]byte(data), &ev) != nil {
				continue
			}
			if ev["type"] == "response.completed" || ev["type"] == "response.incomplete" {
				response, _ = ev["response"].(map[string]any)
			}
		}
		if response == nil {
			t.Fatalf("no terminal response in:\n%s", rec.Body.String())
		}
		return response
	}
	plain := done(t, "stop", Event{Usage: Usage{Input: 72, Output: 6}})
	for _, k := range []string{"reasoning", "service_tier"} {
		if _, ok := plain[k]; ok {
			t.Errorf("a stream with no echo has a %s field: %v", k, plain)
		}
	}
	inc := done(t, "length", Event{Usage: Usage{Input: 72, Output: 6},
		Reasoning: json.RawMessage(`{"effort":"xhigh"}`), ServiceTier: "default"})
	if r, _ := inc["reasoning"].(map[string]any); r["effort"] != "xhigh" || inc["service_tier"] != "default" {
		t.Errorf("response.incomplete = %v, want the echo and tier", inc)
	}
}
