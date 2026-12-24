package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/provider"
)

// codexOneBodyBackend stands in for the ChatGPT backend serving
// gpt-6.3-astra: it keeps each /responses body sent, turns away a tool it
// has no case for with a 400 (video_read, as the backend does; magpie
// can't know which tools it takes), and otherwise answers with a
// response.completed that echoes the tools, tool_choice, reasoning and
// service_tier it was sent. Given events, it answers with those instead.
func codexOneBodyBackend(t *testing.T, events ...string) func() []string {
	t.Helper()
	codexSignedIn(t)
	var mu sync.Mutex
	var sent []string
	model := `{"slug":"gpt-6.3-astra","display_name":"GPT-6.3-Astra","visibility":"list","priority":1,"input_modalities":["text","image"],"context_window":272000,"max_context_window":872000,"supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"},{"effort":"max"}],"service_tiers":[{"id":"priority","name":"Fast"}]}`
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			io.WriteString(w, `{"models":[`+model+`]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		sent = append(sent, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if len(events) > 0 {
			io.WriteString(w, sse(events...))
			return
		}
		var req struct {
			Model       string          `json:"model"`
			ServiceTier string          `json:"service_tier"`
			Reasoning   json.RawMessage `json:"reasoning"`
			ToolChoice  json.RawMessage `json:"tool_choice"`
			Tools       []struct {
				Type string `json:"type"`
			} `json:"tools"`
		}
		json.Unmarshal(b, &req)
		var tools []any
		for _, tl := range req.Tools {
			if tl.Type == "video_read" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `{"error":{"message":"Unsupported tool type: video_read","type":"invalid_request_error","param":"tools[0].type","code":null}}`)
				return
			}
			tools = append(tools, map[string]any{"type": tl.Type})
		}
		resp := map[string]any{"id": "resp_1", "object": "response", "status": "completed", "model": req.Model,
			"reasoning": json.RawMessage(req.Reasoning), "tools": tools, "tool_choice": json.RawMessage(req.ToolChoice),
			"output": []any{}, "usage": map[string]any{"input_tokens": 5, "output_tokens": 1, "total_tokens": 6}}
		if req.ServiceTier != "" {
			resp["service_tier"] = req.ServiceTier
		}
		done, _ := json.Marshal(map[string]any{"type": "response.completed", "response": resp})
		io.WriteString(w, sse(
			`data: {"type":"response.created","response":{"id":"resp_1","model":"`+req.Model+`","status":"in_progress"}}`,
			`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"OK","annotations":[]}]}}`,
			"data: "+string(done)))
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
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := sent
		sent = nil
		return out
	}
}

// orfa1017's report through magpie's fix (899fd170a9): a Codex account's
// /v1/responses request asking for one body is relayed streamed and
// gathered, as a plugin's already is, so what the backend reads is what
// the client sent — a tool the translation has no case for (video_read)
// and its input_video_reference reach it, and its own 400 is the client's
// answer; tool_choice required, the service tier and the effort go as
// sent, streamed or asked for one body, and the reply is the backend's
// response, not magpie's rendering of a translation (tools [],
// tool_choice auto, no service_tier).
func TestCodexOneBodyResponsesRequestRelayedAsSent(t *testing.T) {
	taken := codexOneBodyBackend(t)

	// a tool the translation doesn't know reaches the backend with the
	// video's reference, and the backend's 400 is the client's answer
	for _, stream := range []string{``, `,"stream":false`} {
		code, out := post(t, "/v1/responses", `{"model":"codex/gpt-6.3-astra"`+stream+`,"input":[{"role":"user","content":[{"type":"input_text","text":"Watch it"},{"type":"input_video_reference","execution":"client","video_id":"clip-01"}]}],"tools":[{"type":"video_read","execution":"client"}]}`)
		got := taken()
		if len(got) != 1 {
			t.Fatalf("%s: the backend was asked %d times, want once: %d %s", stream, len(got), code, out)
		}
		for _, want := range []string{`"type":"video_read"`, `"video_id":"clip-01"`, `"input_video_reference"`, `"execution":"client"`} {
			if !strings.Contains(got[0], want) {
				t.Errorf("%s: %s not sent as it came: %s", stream, want, got[0])
			}
		}
		if code != 400 || !strings.Contains(out, "Unsupported tool type: video_read") {
			t.Errorf("%s: video_read: %d %s, want the backend's 400", stream, code, out)
		}
	}

	// tool_choice, the tier and the effort go as sent, and the reply is the
	// backend's response object as its stream ended with it
	code, out := post(t, "/v1/responses", `{"model":"codex/gpt-6.3-astra","stream":false,"tool_choice":"required","service_tier":"priority","reasoning":{"effort":"xhigh"},`+
		`"tools":[{"type":"function","name":"look","parameters":{"type":"object","properties":{}}}],"input":"ping"}`)
	got := taken()
	if len(got) != 1 {
		t.Fatalf("the backend was asked %d times, want once: %d %s", len(got), code, out)
	}
	for _, want := range []string{`"tool_choice":"required"`, `"service_tier":"priority"`, `"effort":"xhigh"`, `"stream":true`} {
		if !strings.Contains(got[0], want) {
			t.Errorf("%s not sent as it came: %s", want, got[0])
		}
	}
	var reply struct {
		Object      string `json:"object"`
		Status      string `json:"status"`
		ToolChoice  string `json:"tool_choice"`
		ServiceTier string `json:"service_tier"`
		Reasoning   struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		Tools []struct {
			Type string `json:"type"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(out), &reply); err != nil {
		t.Fatalf("reply: %v: %s", err, out)
	}
	if code != 200 || reply.Object != "response" || reply.Status != "completed" || reply.ToolChoice != "required" ||
		reply.ServiceTier != "priority" || reply.Reasoning.Effort != "xhigh" || len(reply.Tools) != 1 || reply.Tools[0].Type != "function" {
		t.Errorf("one body: %d %s", code, out)
	}
}

// A ChatGPT account's gathered stream that fails is told as the
// translation told it (toldWhole): a request the backend refused as its
// own fault is a 400 with its code and param, asked nowhere else and
// nobody resting; anything else keeps its status and its words, even an
// error said as a JSON string, which used to fall back to scanning the
// whole event (#10849).
func TestCodexGatheredFailureToldAsTranslated(t *testing.T) {
	for _, c := range []struct {
		name   string
		fail   string
		status int
		want   []string
		code   string
		param  string
	}{
		{
			name:   "request at fault",
			fail:   `{"type":"response.failed","response":{"id":"r1","status":"failed","error":{"message":"The requested Cyber access program is not authorized for this workspace.","type":"invalid_request_error","param":"access_programs.cyber","code":"access_program_not_enabled"}}}`,
			status: 400,
			code:   "access_program_not_enabled",
			param:  "access_programs.cyber",
		},
		{
			name:   "limit",
			fail:   `{"type":"error","error":{"message":"Rate limit reached for gpt-6.3-astra","type":"usage_limit_reached","resets_in_seconds":1200}}`,
			status: 429,
			want:   []string{"Rate limit reached"},
		},
		{
			// a completed event whose response is a failure, which the
			// translation reads as one too
			name:   "completed marked failed",
			fail:   `{"type":"response.completed","response":{"id":"r1","status":"failed","error":{"message":"Rate limit reached for gpt-6.3-astra","type":"usage_limit_reached"},"usage":{"input_tokens":1,"output_tokens":0}}}`,
			status: 429,
			want:   []string{"Rate limit reached"},
		},
		{
			// the caller's words sit in the event, as they do in the
			// reporter's (#10849): only the error string is told, not the
			// event, and its words don't make the failure a rate limit
			name:   "string error",
			fail:   `{"type":"response.failed","response":{"id":"r1","status":"failed","error":"upstream worker exited","instructions":"Explain rate limits"}}`,
			status: 502,
			want:   []string{"upstream worker exited"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			taken := codexOneBodyBackend(t, "data: "+c.fail)
			before := len(taken())
			rec := httptest.NewRecorder()
			req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"codex/gpt-6.3-astra","instructions":"Explain rate limits","input":"ping","store":false}`))
			req.Header.Set("Content-Type", "application/json")
			New().Handler().ServeHTTP(rec, req)
			code, out := rec.Code, rec.Body.String()
			if code != c.status {
				t.Errorf("status %d, want %d: %s", code, c.status, out)
			}
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Errorf("%q missing from: %s", w, out)
				}
			}
			if c.code != "" && (gjson.Get(out, "error.code").String() != c.code || gjson.Get(out, "error.param").String() != c.param) {
				t.Errorf("code/param %q/%q, want %q/%q: %s", gjson.Get(out, "error.code").String(), gjson.Get(out, "error.param").String(), c.code, c.param, out)
			}
			if n := len(taken()) - before; n < 1 || c.name == "request at fault" && n != 1 {
				t.Errorf("the backend was asked %d times; the request at fault is asked once, a busy one as the translation asks it", n)
			}
			if strings.Contains(c.name, "string error") && strings.Contains(out, "Explain rate limits") {
				t.Errorf("the caller's instructions leaked into the error: %s", out)
			}
			if c.name == "limit" && rec.Header().Get("Retry-After") == "" {
				t.Errorf("no Retry-After told: %v", rec.Header())
			}
			if rs := restingNow(t); len(rs) > 0 && c.name == "request at fault" {
				t.Errorf("resting after the request's own 400: %v", rs)
			}
		})
	}
}

// A gathered stream that said some of the reply and then failed is told as
// the failure, as the translation told it: the partial words are not handed
// back as a finished turn.
func TestCodexGatheredFailureAfterText(t *testing.T) {
	codexOneBodyBackend(t,
		`data: {"type":"response.created","response":{"id":"r1","model":"gpt-6.3-astra","status":"in_progress"}}`,
		`data: {"type":"response.output_text.delta","delta":"partial "}`,
		`data: {"type":"response.failed","response":{"id":"r1","status":"failed","error":{"message":"upstream went away","type":"server_error"}}}`)
	code, out := post(t, "/v1/responses", `{"model":"codex/gpt-6.3-astra","input":"ping"}`)
	if code != 502 || !strings.Contains(out, "upstream went away") {
		t.Errorf("status %d: %s, want the stream's failure", code, out)
	}
	if strings.Contains(out, `"output"`) && strings.Contains(out, "partial ") {
		t.Errorf("the partial words went as a reply: %s", out)
	}
}

// A gathered reply the stream gave without object or status gets them
// (withResponseObject), and one with incomplete_details is incomplete.
func TestWithResponseObjectFillsWhatTheStreamLeftOut(t *testing.T) {
	for _, c := range []struct {
		in     string
		object string
		status string
	}{
		{`{"id":"r1"}`, "response", "completed"},
		{`{"id":"r1","incomplete_details":{"reason":"max_output_tokens"}}`, "response", "incomplete"},
		{`{"id":"r1","object":"response","status":"completed"}`, "response", "completed"},
		{`{"id":"r1","status":"incomplete","incomplete_details":{"reason":"content_filter"}}`, "response", "incomplete"},
	} {
		got := withResponseObject(json.RawMessage(c.in))
		if gjson.GetBytes(got, "object").String() != c.object || gjson.GetBytes(got, "status").String() != c.status {
			t.Errorf("%s: got %s, want object %q status %q", c.in, got, c.object, c.status)
		}
	}
}

// accomplish's report through eed10f5b9: a ChatGPT API account
// (chatgpt-api) only streams, so a one-body Responses request to it was
// translated too, and video_read, its input_video_reference and
// tool_choice required were dropped and the reply a 200 saying tools [].
// Gathered now like a Codex account's: what the client sent reaches
// OpenAI's Responses, its 400 is the answer, and the reply is the
// stream's own response.
func TestChatGPTAPIOneBodyResponsesRelayedAsSent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))

	f := &fake{t: t, reply: sse(
		`data: {"type":"response.created","response":{"id":"r1","model":"gpt-5.5","status":"in_progress"}}`,
		`data: {"type":"response.output_text.delta","delta":"pong"}`,
		`data: {"type":"response.completed","response":{"id":"r1","object":"response","status":"completed","tools":[{"type":"function","name":"look"}],"tool_choice":"required","usage":{"input_tokens":7,"output_tokens":1}}}`),
		refuse: func(body []byte) (int, string) {
			if strings.Contains(string(body), `"video_read"`) {
				return 400, `{"error":{"message":"Unsupported tool type: video_read","type":"invalid_request_error","param":"tools[0].type","code":null}}`
			}
			return 0, ""
		}}
	up := httptest.NewServer(f)
	t.Cleanup(up.Close)
	t.Cleanup(provider.SIWCForTest(up.URL, up.URL+"/v1"))

	auth, _ := json.Marshal(map[string]any{
		"clientId": "oaiapp_1", "hostId": "urn:uuid:00000000-0000-4000-8000-000000000000", "sub": "user-1",
		"email": "me@example.com", "access": "at-live", "refresh": "rt-live",
		"expires": time.Now().Add(time.Hour), "scopes": []string{"chatgpt.tokens.use.direct"},
	})
	dir := filepath.Dir(provider.Path())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal([]map[string]any{{
		"agent": provider.ChatGPTAPIID, "user": "me@example.com", "plan": "plus", "on": true, "auth": json.RawMessage(auth),
	}})
	if err := os.WriteFile(filepath.Join(dir, "logins.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	asked := `"tool_choice":"required","tools":[{"type":"video_read","execution":"client"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"client","video_id":"clip-01"},{"type":"input_text","text":"Inspect clip-01 using video_read."}]}]}`
	for _, stream := range []string{"true", "false"} {
		f.got, f.path = nil, ""
		code, out := post(t, "/v1/responses", `{"model":"chatgpt-api/gpt-5.5","stream":`+stream+`,`+asked)
		for _, want := range []string{`"type":"video_read"`, `"video_id":"clip-01"`, `"tool_choice":"required"`} {
			if !strings.Contains(string(f.got), want) {
				t.Errorf("stream %s: %s not sent: %s", stream, want, f.got)
			}
		}
		if code != 400 || !strings.Contains(out, "Unsupported tool type: video_read") {
			t.Errorf("stream %s: %d %s, want OpenAI's 400", stream, code, out)
		}
	}

	// a tool it takes is answered whole with the response OpenAI's stream
	// ended with, its tools and tool_choice as it said them, not magpie's
	// rendering of a translation
	f.got = nil
	code, out := post(t, "/v1/responses", `{"model":"chatgpt-api/gpt-5.5","tool_choice":"required","tools":[{"type":"function","name":"look","parameters":{"type":"object","properties":{}}}],"input":"ping"}`)
	var reply struct {
		Object     string `json:"object"`
		Status     string `json:"status"`
		ToolChoice string `json:"tool_choice"`
		Tools      []struct {
			Type string `json:"type"`
		} `json:"tools"`
		Output []any `json:"output"`
	}
	json.Unmarshal([]byte(out), &reply)
	if code != 200 || reply.Object != "response" || reply.Status != "completed" || reply.ToolChoice != "required" ||
		len(reply.Tools) != 1 || reply.Tools[0].Type != "function" || len(reply.Output) != 1 || !strings.Contains(out, "pong") {
		t.Errorf("function: %d %s\nsent %s", code, out, f.got)
	}
}
