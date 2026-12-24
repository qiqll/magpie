package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/tidwall/gjson"

	"github.com/yetone/magpie/internal/provider"
)

// turnMeta is Codex 0.177's metadata of a turn on model, with what a JSON
// writer could put another way.
func turnMeta(model string) string {
	return `{"installation_id":"11111111-2222-3333-4444-555555555555","session_id":"s-1","agent_name":"/root","turn_id":"t-1",` +
		`"window_number":0,"request_kind":"turn","workspaces":{"/w/工 <a>&b":{"model":"kept"}}, "turn_started_at_unix_ms":1798017181829,` +
		`"model":"` + model + `","reasoning_effort":"medium"}`
}

// turnMetaBody is a turn's body as Codex writes it, its metadata a string
// in client_metadata.
func turnMetaBody(model, meta string) string {
	return `{"model":"` + model + `","input":[` + userPing + `],"stream":true, "store":false,"client_metadata":{"x-codex-installation-id":"11111111-2222-3333-4444-555555555555",` +
		`"x-codex-turn-metadata":"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(meta) + `","z":"<&>"}}`
}

func turnMetaAsk(t *testing.T, s *Server, path, model, header, body string, also ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer chatgpt-token")
	req.Header.Set("chatgpt-account-id", "acct-1")
	req.Header.Set("User-Agent", "codex_cli_rs/0.177.4 (Mac OS 26.2.0; arm64) Apple_Terminal/455")
	req.Header.Set("originator", "codex_cli_rs")
	req.Header.Set("x-codex-turn-metadata", header)
	for i := 0; i+1 < len(also); i += 2 {
		req.Header.Set(also[i], also[i+1])
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("%s, %s: %d %s", path, model, rec.Code, rec.Body)
	}
	return rec
}

const turnMetaKey = "client_metadata.x-codex-turn-metadata"

// metaHeard is what the stand-in ChatGPT backend got: each turn's headers
// and its body.
type metaHeard struct {
	mu     sync.Mutex
	header []http.Header
	body   [][]byte
	// refuses is a model the upstream says it doesn't serve
	refuses string
}

func (h *metaHeard) last(t *testing.T) (http.Header, []byte) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.body) == 0 {
		t.Fatal("the backend was never asked")
	}
	return h.header[len(h.header)-1], h.body[len(h.body)-1]
}

func metaBackend(t *testing.T) *metaHeard {
	t.Helper()
	heard := &metaHeard{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if !strings.HasSuffix(r.URL.Path, "/responses") {
			w.WriteHeader(404)
			return
		}
		heard.mu.Lock()
		heard.header = append(heard.header, r.Header.Clone())
		heard.body = append(heard.body, b)
		refuses := heard.refuses
		heard.mu.Unlock()
		if refuses != "" && refuses == modelOf(b) {
			w.WriteHeader(400)
			io.WriteString(w, `{"detail":"The '`+refuses+`' model is not supported when using Codex with a ChatGPT account."}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, sse(
			`data: {"type":"response.created","response":{"id":"r1","model":"`+modelOf(b)+`"}}`,
			`data: {"type":"response.output_text.delta","delta":"pong"}`,
			`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","role":"assistant","id":"msg_1","status":"completed","content":[{"type":"output_text","text":"pong"}]}}`,
			`data: {"type":"response.completed","response":{"id":"r1","model":"`+modelOf(b)+`","usage":{"input_tokens":7,"output_tokens":1}}}`))
	}))
	t.Cleanup(up.Close)
	was := provider.CodexBase
	provider.CodexBase = up.URL + "/backend-api/codex"
	t.Cleanup(func() { provider.CodexBase = was })
	return heard
}

// Codex names its turn's model in the turn's metadata too, and asked for a
// routing group it named the group there: text the user typed, sent on to
// ChatGPT with every turn. Each try names the model it asks for now, the
// header and the body alike, and nothing else of the metadata changes.
func TestCodexMainTurnMetadataNamesTheModelAsked(t *testing.T) {
	for _, path := range []string{CodexPath + "/responses", "/v1/responses"} {
		t.Run(path, func(t *testing.T) {
			codexSignedIn(t, "spare@example.com")
			os.WriteFile(filepath.Join(os.Getenv("HOME"), ".codex", "models_cache.json"), []byte(`{"models":[{"slug":"gpt-5.6-sol"},{"slug":"gpt-6.2-sol"}]}`), 0o600)
			heard := metaBackend(t)
			heard.refuses = "gpt-5.6-sol"
			if err := provider.SaveGroup(provider.Group{ID: "mine", Name: "mine", Members: []string{"codex/gpt-5.6-sol", "codex/gpt-6.2-sol"}, Routing: provider.Ordered}); err != nil {
				t.Fatal(err)
			}
			s := New()
			for _, on := range []struct {
				model string
				want  []string
			}{{"group/mine", []string{"gpt-5.6-sol", "gpt-6.2-sol"}}, {"codex/gpt-6.2-sol", []string{"gpt-6.2-sol"}}} {
				before := len(heard.body)
				rec := httptest.NewRecorder()
				req := httptest.NewRequest("POST", path, strings.NewReader(turnMetaBody(on.model, turnMeta(on.model))))
				req.Header.Set("Authorization", "Bearer "+TokenFor("codex"))
				req.Header.Set("User-Agent", "codex_cli_rs/0.177.4 (Mac OS 26.2.0; arm64) Apple_Terminal/455")
				req.Header.Set("originator", "codex_cli_rs")
				req.Header.Set("x-codex-turn-metadata", turnMeta(on.model))
				s.Handler().ServeHTTP(rec, req)
				if rec.Code != 200 || !strings.Contains(rec.Body.String(), "pong") {
					t.Fatalf("%s: %d %s", on.model, rec.Code, rec.Body)
				}
				heard.mu.Lock()
				headers, bodies := heard.header[before:], heard.body[before:]
				heard.mu.Unlock()
				var asked []string
				for i, b := range bodies {
					to := modelOf(b)
					if len(asked) == 0 || asked[len(asked)-1] != to {
						asked = append(asked, to)
					}
					if got := headers[i].Values("X-Codex-Turn-Metadata"); len(got) != 1 || got[0] != turnMeta(to) {
						t.Errorf("%s, on %s: the header\n%q, want\n%s", on.model, to, got, turnMeta(to))
					}
					if got := gjson.GetBytes(b, turnMetaKey).Str; got != turnMeta(to) {
						t.Errorf("%s, on %s: client_metadata\n%s, want\n%s", on.model, to, got, turnMeta(to))
					}
				}
				if !slices.Equal(asked, on.want) {
					t.Errorf("%s: ChatGPT was asked for %q, want %q", on.model, asked, on.want)
				}
			}
		})
	}
}

// On Codex's own sign-in a turn goes as Codex wrote it, whatever its
// metadata names; one magpie put on another model (a subagent on its
// lead's) names that one, every other byte of its metadata as it was.
func TestCodexMainTurnMetadataOnCodexSignIn(t *testing.T) {
	codexSignedIn(t)
	heard := metaBackend(t)
	if err := provider.SetCodexSubagentModel(provider.CodexSubagentLead); err != nil {
		t.Fatal(err)
	}
	s := New()
	path := CodexPath + "/responses"
	for _, named := range []string{"gpt-5.5", "gpt-5.5-other"} {
		meta := turnMeta(named)
		sent := turnMetaBody("gpt-5.5", meta)
		turnMetaAsk(t, s, path, "gpt-5.5", meta, sent, "session_id", "lead-1")
		h, b := heard.last(t)
		if string(b) != sent || h.Get("x-codex-turn-metadata") != meta {
			t.Errorf("a turn Codex asked directly was changed:\n%s\n%s, want\n%s\n%s", h.Get("x-codex-turn-metadata"), b, meta, sent)
		}
	}
	for _, asked := range []string{"gpt-5.6-luna", "group/mine"} {
		sent := turnMetaBody(asked, turnMeta(asked))
		turnMetaAsk(t, s, path, asked, turnMeta(asked), sent, "session_id", "worker-2", "x-openai-subagent", "collab_spawn", "x-codex-parent-thread-id", "lead-1")
		h, b := heard.last(t)
		// the body's members are written in another order when its model is
		// changed (withModel), and say the same
		var got, want any
		json.Unmarshal(b, &got)
		json.Unmarshal([]byte(turnMetaBody("gpt-5.5", turnMeta("gpt-5.5"))), &want)
		if !reflect.DeepEqual(got, want) || h.Get("x-codex-turn-metadata") != turnMeta("gpt-5.5") {
			t.Errorf("a subagent asked on %s, put on its lead's model:\n%s\n%s, want\n%s", asked, h.Get("x-codex-turn-metadata"), b, want)
		}
	}
}

// Codex's web.run on a group is searched on a ChatGPT account of it, its
// metadata naming the model searched on.
func TestCodexMainSearchMetadataNamesTheModelAsked(t *testing.T) {
	codexSignedIn(t, "spare@example.com")
	var heads []http.Header
	var models []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		heads, models = append(heads, r.Header.Clone()), append(models, modelOf(b))
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"output":"news"}`)
	}))
	t.Cleanup(up.Close)
	was := provider.CodexBase
	provider.CodexBase = up.URL + "/backend-api/codex"
	t.Cleanup(func() { provider.CodexBase = was })
	if err := provider.SaveGroup(provider.Group{ID: "mine", Name: "mine", Members: []string{"codex/gpt-5.5"}}); err != nil {
		t.Fatal(err)
	}
	turnMetaAsk(t, New(), CodexPath+"/alpha/search", "group/mine", turnMeta("group/mine"), codexSearchBody("group/mine"))
	if len(heads) != 1 || models[0] != "gpt-5.5" || heads[0].Get("x-codex-turn-metadata") != turnMeta("gpt-5.5") {
		t.Fatalf("searched on %q with %v", models, heads)
	}
}
