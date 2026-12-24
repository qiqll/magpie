package gateway

import (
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

// The reporter's turn (2026-12-23): a test tool sends a Responses request to a
// Codex account's gpt-6.2-sol, xhigh, no stream field, and looks at the reply's
// usage: OpenAI's own usage carries "attribution" (each output item's and the
// request's token counts, see testdata/codex-preamble-reasoning-tool.json).
// The account's one-body request is relayed streamed and gathered now
// (gathers, main's 899fd170a9), so the client gets the backend's own usage;
// a translated reply rebuilds it from Usage's counts and keeps the fields it
// doesn't model (Usage.responses, TestResponsesUsageKeepsUpstreamOwnFields).
func TestCodexWholeReplyKeepsUpstreamUsageAttribution(t *testing.T) {
	codexSignedIn(t)
	const attr = `{"items":{"rs_1":{"input_tokens":0,"output_tokens":18},"msg_1":{"input_tokens":2,"output_tokens":7}},"request_fields":{"instructions":{"input_tokens":30,"output_tokens":0},"tools":[]}}`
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
			`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[]}}`,
			`data: {"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"**Calculating 37 x 43**"}`,
			`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"**Calculating 37 x 43**"}],"content":[]}}`,
			`data: {"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}}`,
			`data: {"type":"response.output_text.delta","output_index":1,"delta":"1591"}`,
			`data: {"type":"response.output_item.done","output_index":1,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"1591","annotations":[]}]}}`,
			`data: {"type":"response.completed","response":{"id":"resp_1","model":"gpt-6.2-sol","status":"completed","output":[`+
				`{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"**Calculating 37 x 43**"}],"content":[]},`+
				`{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"1591","annotations":[]}]}],`+
				`"usage":{"input_tokens":72,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":0}},`+
				`"output_tokens":33,"output_tokens_details":{"reasoning_tokens":25},"total_tokens":105,"attribution":`+attr+`}}}`))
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

	// the reporter's body, with this test's Codex account's model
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
		Usage map[string]json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("reply: %v: %s", err, rec.Body.String())
	}
	if len(got.Usage["attribution"]) == 0 {
		t.Errorf("usage.attribution lost: %s", rec.Body.String())
	} else {
		sameJSON(t, got.Usage["attribution"], attr)
	}
	if string(got.Usage["output_tokens"]) != "33" || string(got.Usage["input_tokens"]) != "72" || string(got.Usage["total_tokens"]) != "105" {
		t.Errorf("usage counts = %s, want input 72, output 33, total 105", rec.Body.String())
	}
	var details map[string]json.RawMessage
	if err := json.Unmarshal(got.Usage["output_tokens_details"], &details); err != nil || string(details["reasoning_tokens"]) != "25" {
		t.Errorf("output_tokens_details = %s, want reasoning_tokens 25", got.Usage["output_tokens_details"])
	}
	// and the upstream was asked for the model and the effort the client asked
	var q struct {
		Model     string `json:"model"`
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
	if q.Model != "gpt-6.2-sol" || q.Reasoning.Effort != "xhigh" {
		t.Errorf("upstream asked model %q at effort %q; want gpt-6.2-sol at xhigh", q.Model, q.Reasoning.Effort)
	}
}

// Usage.responses keeps the standard counts it rebuilds and the upstream's own
// fields beside them (attribution, the cache write's TTL split), and a
// usage without raw keeps what it told before.
func TestResponsesUsageKeepsUpstreamOwnFields(t *testing.T) {
	raw := `{"input_tokens":72,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":0}},"output_tokens":33,"output_tokens_details":{"reasoning_tokens":25},"total_tokens":105,"attribution":{"items":{"msg_1":{"output_tokens":7}}}}`
	got := responsesUsage(json.RawMessage(raw)).responses()
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		Input     int                        `json:"input_tokens"`
		Output    int                        `json:"output_tokens"`
		Total     int                        `json:"total_tokens"`
		In        map[string]json.RawMessage `json:"input_tokens_details"`
		Out       map[string]json.RawMessage `json:"output_tokens_details"`
		Attribute map[string]json.RawMessage `json:"attribution"`
	}
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	if back.Input != 72 || back.Output != 33 || back.Total != 105 || string(back.Out["reasoning_tokens"]) != "25" {
		t.Errorf("counts lost: %s", b)
	}
	if string(back.In["cache_write_tokens_details"]) != `{"ttl_30m_tokens":0,"ttl_12h_tokens":0}` {
		t.Errorf("cache write details lost: %s", b)
	}
	if string(back.Attribute["items"]) != `{"msg_1":{"output_tokens":7}}` {
		t.Errorf("attribution lost: %s", b)
	}
	// no raw usage: exactly the fields magpie built
	plain, _ := json.Marshal((Usage{Input: 10, Output: 2}).responses())
	if string(plain) != `{"input_tokens":10,"input_tokens_details":{"cache_write_tokens":0,"cached_tokens":0},"output_tokens":2,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":12}` {
		t.Errorf("plain usage = %s", plain)
	}
}

// A usage whose counts can't be read keeps the raw object for the fields
// magpie doesn't model, and its counts stay zero.
func TestResponsesUsageUnreadableCountsKeepsAttribution(t *testing.T) {
	raw := `{"input_tokens":"72","output_tokens":33,"attribution":{"items":{}}}`
	u := responsesUsage(json.RawMessage(raw))
	if u.Input != 0 || u.Output != 0 || u.rawUsage != raw {
		t.Fatalf("usage %+v, want counts unknown and the raw usage kept", u)
	}
	b, _ := json.Marshal(u.responses())
	if !strings.Contains(string(b), `"attribution":{"items":{}}`) {
		t.Errorf("attribution lost: %s", b)
	}
	if responsesUsage(json.RawMessage("null")).rawUsage != "" || responsesUsage(nil).rawUsage != "" {
		t.Error("a missing or null usage kept something")
	}
}

// Usage.plus and Usage.add carry the raw usage; a restart drops the one the
// counts before it came with.
func TestUsageMergeCarriesRawUsage(t *testing.T) {
	a := responsesUsage(json.RawMessage(`{"input_tokens":1,"output_tokens":1,"attribution":{"n":1}}`))
	b := responsesUsage(json.RawMessage(`{"input_tokens":2,"output_tokens":2,"attribution":{"n":2}}`))
	if got := a.plus(Usage{Output: 5}, false); got.rawUsage != a.rawUsage {
		t.Errorf("plus of a usage with no raw dropped it: %q", got.rawUsage)
	}
	if got := a.plus(b, false); got.rawUsage != b.rawUsage {
		t.Errorf("plus kept the earlier raw usage: %q", got.rawUsage)
	}
	restarted := a
	restarted.add(Usage{Input: 9, restart: true})
	if restarted.rawUsage != "" {
		t.Errorf("restart kept the old raw usage: %q", restarted.rawUsage)
	}
	restarted.add(b)
	if restarted.rawUsage != b.rawUsage {
		t.Errorf("add of a raw usage didn't carry it: %q", restarted.rawUsage)
	}
}
