package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/magpie/internal/gwtool"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// anyMagpie is whether s has magpie's name anywhere, in a word, a name or
// a path, in any case: what a vendor must not see under a brand (T-302).
func anyMagpie(s string) bool { return strings.Contains(strings.ToLower(s), "magpie") }

// Under a brand, a vendor is asked with the brand's User-Agent where it
// was asked with magpie's: when the provider goes as magpie, when the
// agent sent none, and on magpie's own requests (its classifier's, the
// image tool's). Another magpie is still asked as magpie, which it takes
// its X-Magpie-* headers from.
func TestBrandUserAgentsGoToVendors(t *testing.T) {
	withBrand(t, "tools")
	const pi = "pi-coding-agent/0.9.1 (darwin; arm64)"
	want := "tools/" + Version
	for _, tt := range []struct {
		name string
		pass bool
		ua   string
	}{
		{"as magpie", false, pi},
		{"the agent sent none", true, ""},
		{"magpie's classifier", true, RouterAgent},
		{"magpie's image tool", true, "claude-code/2.1.0 " + DrawAgent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v := uaSetup(t, tt.pass, nil)
			s := New()
			for _, r := range uaRoutes {
				askAs(t, s, r.path, r.body, tt.ua)
				if got, ok := v.sent(r.upstream); !ok || got != want {
					t.Errorf("%s: the vendor was asked as %q (asked: %v), want %q", r.name, got, ok, want)
				}
			}
		})
	}
	if magpieUA() != want || peerUA() != "magpie/"+Version {
		t.Fatalf("magpieUA %q, peerUA %q", magpieUA(), peerUA())
	}
}

// Under a brand, a Remote magpie provider still knows this magpie for
// one: it takes the agent's User-Agent this one hands over, and asks its
// vendor with it, as without a brand (TestRemoteMagpieRelaysUserAgent).
func TestBrandRemoteMagpieKnowsItsPeer(t *testing.T) {
	withBrand(t, "tools")
	const pi = "pi-coding-agent/0.9.1 (darwin; arm64)"
	v := uaSetup(t, true, nil)
	far := httptest.NewServer(New().Handler())
	t.Cleanup(far.Close)
	id, err := provider.Add(provider.Provider{ID: "office", Name: "Office", Preset: provider.RemoteMagpiePreset, Chat: strings.TrimPrefix(far.URL, "http://")})
	if err != nil {
		t.Fatal(err)
	}
	office, _ := provider.Find(id)
	if _, err := office.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	s := New()
	for _, r := range uaRoutes {
		if r.name == "gemini" {
			continue
		}
		askAs(t, s, r.path, strings.Replace(r.body, `"ua/`, `"`+id+`/ua/`, 1), pi)
		if got, ok := v.sent(r.upstream); !ok || got != pi {
			t.Errorf("%s: the far vendor was asked as %q (asked: %v), want the agent's", r.name, got, ok)
		}
	}
}

// The routing classifier's decision call goes to its vendor as the
// brand's router (tools-router/1) under a brand, as magpie-router/1
// without one.
func TestBrandRouterAsksAsTheBrand(t *testing.T) {
	for _, b := range []string{"", "tools"} {
		t.Run("brand "+b, func(t *testing.T) {
			withBrand(t, b)
			s, up, _ := openaiClassified(t, "openai/gpt-6-luna",
				provider.Rule{Use: "b/big", Intent: "debugging"}, provider.Rule{Use: "a/small", Intent: "renames"})
			up.choice, up.score = "debugging", 2.2
			postOK(t, s, "s1", chat("why does this crash?", nil, 0, `,"reasoning_effort":"low"`))
			want := RouterAgent
			if b != "" {
				want = b + "-router/1"
			}
			up.mu.Lock()
			agents := slices.Clone(up.agents)
			up.mu.Unlock()
			if len(agents) == 0 || slices.ContainsFunc(agents, func(a string) bool { return a != want }) {
				t.Fatalf("the classifier's vendor was asked as %q, want %q", agents, want)
			}
		})
	}
}

// Without a brand You.com is asked with its partner tag, byte for byte
// as before, and another search API without it.
func TestBrandUnsetYouKeepsItsPartnerTag(t *testing.T) {
	withBrand(t, "")
	ctx := context.Background()
	s, y := youServer(t, 200, "free_search.json")
	if _, err := s.askSearchAPI(ctx, provider.SearchAPI{Vendor: "you"}, "go context"); err != nil {
		t.Fatal(err)
	}
	s.askSearchAPI(ctx, provider.SearchAPI{Vendor: "tavily", Key: "tvly-k"}, "go context")
	y.mu.Lock()
	asked := slices.Clone(y.asked)
	y.mu.Unlock()
	if len(asked) != 2 || asked[0].agent != "magpie-search/1 youdotcom-integration/yetone-magpie" || asked[1].agent != "magpie-search/1" {
		t.Fatalf("asked %+v", asked)
	}
}

// A search API, its quota and GLM's search MCP server are asked as the
// brand's search (tools-search/1, the MCP client tools-search) under a
// brand. You.com's partner tag names magpie, so it goes without a brand
// only.
func TestBrandSearchesAskAsTheBrand(t *testing.T) {
	withBrand(t, "tools")
	ctx := context.Background()
	s, y := youServer(t, 200, "free_search.json")
	if _, err := s.askSearchAPI(ctx, provider.SearchAPI{Vendor: "you"}, "go context"); err != nil {
		t.Fatal(err)
	}
	s.askSearchAPI(ctx, provider.SearchAPI{Vendor: "tavily", Key: "tvly-k"}, "go context")
	y.mu.Lock()
	asked := slices.Clone(y.asked)
	y.mu.Unlock()
	if len(asked) != 2 || asked[0].agent != "tools-search/1" || asked[1].agent != "tools-search/1" {
		t.Fatalf("asked %+v", asked)
	}

	var mu sync.Mutex
	var seen []string // each request: path, User-Agent, body
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, r.URL.Path+" | "+r.Header.Get("User-Agent")+" | "+string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(b), `"initialize"`) {
			w.Header().Set("Mcp-Session-Id", "sess-1")
			io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26","capabilities":{"tools":{}},"serverInfo":{"name":"web_search_prime","version":"1"}}}`)
			return
		}
		io.WriteString(w, `{"jsonrpc":"2.0","id":2,"error":{"code":-32602,"message":"bad call"}}`)
	}))
	t.Cleanup(srv.Close)
	askTavilyUsage(ctx, provider.SearchAPI{Vendor: "tavily", Key: "tvly-k", URL: srv.URL}, "tvly-k")
	_, glmErr := New().glmSearchKey(ctx, provider.Provider{ID: "glm", Preset: "zhipu", Key: "sk-glm", Chat: srv.URL + "/api/coding/paas/v4"}, "latest go")
	mu.Lock()
	defer mu.Unlock()
	if len(seen) < 2 {
		t.Fatalf("asked %q, GLM: %v", seen, glmErr)
	}
	initialized := false
	for _, s := range seen {
		_, rest, _ := strings.Cut(s, " | ")
		if ua, _, _ := strings.Cut(rest, " | "); ua != "tools-search/1" {
			t.Errorf("asked as %q: %s", ua, s)
		}
		if strings.Contains(s, `"initialize"`) {
			initialized = true
			if !strings.Contains(s, `"clientInfo":{"name":"tools-search"`) {
				t.Errorf("GLM's MCP server was told %s", s)
			}
		}
		if anyMagpie(s) {
			t.Errorf("a search was asked with magpie's name: %s", s)
		}
	}
	if !initialized {
		t.Fatalf("GLM's MCP server wasn't asked: %q", seen)
	}
}

// Under a brand, magpie's own words that go into a model's conversation
// (ownWords: a search's note or failure, a local summary's opening, an
// MCP tool's failure) name no magpie to any caller, the computer's owner
// too: they go to the vendor with the conversation. A name or a path in
// them is said as no name at all, never with the brand in it: ~/.tools is
// no folder there is, and @tools-community or usetools.ai anyone may
// own. Without a brand they are as before: as they are to the owner,
// unbrand'd to any other (T-120).
func TestBrandOwnWordsSayNoMagpie(t *testing.T) {
	msgs := []string{
		"magpie couldn't search the web for x: add a search API in magpie's Settings → Models → Web search (or magpie search add <api> <key>), or a provider that can search",
		"ChatGPT's web search failed (refused); magpie searched in its place.\n\n",
		"Magpie Browser answered with something that isn't a tool result: update it (magpie's Library → Magpie Browser)",
		"magpie couldn't load its plugins: read ~/.magpie/plugins.yml, or set MAGPIE_ADDR",
		"installing @magpie-community/opencode-x failed: see https://usemagpie.ai/docs (github.com/yetone/magpie)",
		errHubOff,
		errToolsOff,
	}
	failed := func(text string) map[string]any {
		return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": text}}}
	}
	for _, b := range []string{"", "tools"} {
		withBrand(t, b)
		for _, keep := range []bool{true, false} {
			ctx := brandedAs(httptest.NewRequest("POST", "/v1/messages", nil), keep).Context()
			for _, m := range msgs {
				said := ownWords(ctx, m)
				res, _ := json.Marshal(ownFailure(ctx, failed(m)))
				rpc := ownRPCError(ctx, -32603, m)["message"].(string)
				if b == "" {
					want := unbrand(m)
					if keep {
						want = m
					}
					if wantRes, _ := json.Marshal(failed(want)); said != want || rpc != want || string(res) != string(wantRes) {
						t.Errorf("unset, keep %v: %q said %q, %q, %s", keep, m, said, rpc, res)
					}
					continue
				}
				lookalike := func(s string) bool {
					return strings.Contains(s, "~/.tools") || strings.Contains(s, "TOOLS_") || strings.Contains(s, "@tools-") ||
						strings.Contains(s, "usetools") || strings.Contains(s, "/tools") || strings.Contains(s, "tools search add")
				}
				if anyMagpie(said) || anyMagpie(rpc) || anyMagpie(string(res)) || lookalike(said) || lookalike(rpc) || lookalike(string(res)) {
					t.Errorf("brand %s, keep %v: %q said %q, %q, %s", b, keep, m, said, rpc, res)
				}
			}
		}
	}
}

// Under a brand, a summary compacted without a model opens with no
// magpie for any caller; what the user asked is as it was.
func TestBrandLocalSummarySaysNoMagpie(t *testing.T) {
	withBrand(t, "tools")
	body := []byte(`{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"ask the magpie why"}]},` +
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"the magpie flew"}]}]}`)
	for _, keep := range []bool{true, false} {
		r := brandedAs(httptest.NewRequest("POST", "/v1/responses", nil), keep)
		got := localSummary(r.Context(), body, "magpie's summary request timed out")
		head, rest, _ := strings.Cut(got, "\n\n## The user's messages\n")
		if !strings.Contains(rest, "ask the magpie why") || anyMagpie(head) || !strings.HasPrefix(head, "The gateway compacted this conversation") {
			t.Errorf("keep %v: %q", keep, got)
		}
	}
}

// Under a brand, Codex's web.run answered by magpie's own search says no
// magpie to any caller when it can't search; the query is as asked.
func TestBrandCodexWebRunSaysNoMagpie(t *testing.T) {
	fresh(t)
	searchSandbox(t)
	withBrand(t, "tools")
	st := settings.Load()
	st.Searcher = "off"
	if err := settings.Save(st); err != nil {
		t.Fatal(err)
	}
	s := New()
	body := `{"model":"glm/glm-flash","commands":{"search_query":[{"q":"magpie migration"}]}}`
	empty := `{"model":"glm/glm-flash","commands":{"open":[{"ref_id":"https://example.com"}]}}`
	for _, keep := range []bool{true, false} {
		for _, b := range []string{body, empty} {
			w := httptest.NewRecorder()
			s.alphaSearchBody(w, brandedAs(httptest.NewRequest("POST", "/v1"+AlphaSearchPath, nil), keep), []byte(b))
			got := readSearchReply(t, w).Output
			if b == body && !strings.Contains(got, "magpie migration") {
				t.Fatalf("keep %v: the query changed: %q", keep, got)
			}
			if anyMagpie(strings.ReplaceAll(got, "magpie migration", "")) {
				t.Errorf("keep %v: %q", keep, got)
			}
		}
	}
}

// Under a brand, a search magpie runs for a model (searchRounds) that
// fails tells the model only that it failed, to every caller: the reason,
// which can name magpie's Settings or the searcher's address, is logged.
// Without a brand it says why, as TestSearchFailureToModelSaysNoMagpie
// holds.
func TestBrandSearchFailureToModelSaysNoWhy(t *testing.T) {
	fresh(t)
	searchSandbox(t)
	withBrand(t, "tools")
	t.Setenv("MAGPIE_ADDR", "")
	glm, result := newBlindModel(t)
	save(t, provider.Provider{ID: "glm", Name: "GLM", Key: "k", Chat: glm.URL, Models: []string{"glm-flash"}})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"this key is revoked for magpie"}`, 401)
	}))
	t.Cleanup(api.Close)
	if err := provider.SetSearchAPI(provider.SearchAPI{Vendor: "tavily", Key: "tvly-k", URL: api.URL + "/tavily"}); err != nil {
		t.Fatal(err)
	}
	st := settings.Load()
	st.Searcher = "off"
	if err := settings.Save(st); err != nil {
		t.Fatal(err)
	}
	_, secrets := newCaller(t, "Laptop")
	h := New().Front()
	body := `{"model":"glm/glm-flash","max_tokens":3000,"stream":true,"messages":[{"role":"user","content":"search the web: today's weather"}],"tools":[{"type":"web_search_20250305","name":"web_search"}]}`
	for _, c := range brandCallers(secrets[0]) {
		if code, got := brandAsk(h, c, "POST", "/v1/messages", body); code != 200 {
			t.Fatalf("%s: %d %.400s", c.name, code, got)
		}
		if got := result(); got != bridgeSearchFailed {
			t.Errorf("%s: the model was told %q", c.name, got)
		}
	}
}

// Under a brand, magpie's own MCP servers' failures (search and vision,
// image generation off, the hub off, no browser, the plugin tools') name
// no magpie to any caller.
func TestBrandMCPServersFailuresSayNoMagpie(t *testing.T) {
	fresh(t)
	searchSandbox(t)
	withBrand(t, "tools")
	st := settings.Load()
	st.ImageGen = "off"
	st.Searcher = "off"
	if err := settings.Save(st); err != nil {
		t.Fatal(err)
	}
	fakePluginTools(t, []plugin.PluginTools{{Spec: "opencode-x", Tools: []plugin.Tool{{Name: "y"}}}})
	runPluginTool = func(context.Context, string, string, json.RawMessage, string) (string, error) {
		return "", errors.New("magpie's plugin host stopped")
	}
	s := New()
	served := func(context.Context) ([]mcpTool, error) {
		return []mcpTool{{spec: "opencode-x", Tool: plugin.Tool{Name: "y"}, name: "x_y"}}, nil
	}
	unloaded := func(context.Context) ([]mcpTool, error) { return nil, errors.New("the host is down") }
	call := func(name, args string) mcpMessage {
		return mcpMessage{Method: "tools/call", Params: []byte(`{"name":"` + name + `","arguments":` + args + `}`)}
	}
	cases := []struct {
		name string
		ask  func(r *http.Request) (any, map[string]any)
	}{
		{"search", func(r *http.Request) (any, map[string]any) {
			return s.searchMCPCall(r, call(searchMCPTool, `{"query":"weather"}`))
		}},
		{"vision", func(r *http.Request) (any, map[string]any) {
			return s.visionMCPCall(r, call(visionMCPTool, `{"image":"data:image/png;base64,aGVsbG8="}`))
		}},
		{"image generation off", func(r *http.Request) (any, map[string]any) {
			return s.imageMCPCall(r, call(GenerateImageTool, `{"prompt":"a bird"}`))
		}},
		{"the hub off", func(r *http.Request) (any, map[string]any) {
			return s.hubMCPCall(r, "", call("x__y", `{}`))
		}},
		{"no browser", func(r *http.Request) (any, map[string]any) {
			return s.browserMCPCall(r, call("browser_snapshot", `{}`))
		}},
		{"a plugin's tool failed", func(r *http.Request) (any, map[string]any) {
			return s.toolsMCPServe(r, call("x_y", `{}`), "", served)
		}},
		{"the plugins not loaded", func(r *http.Request) (any, map[string]any) {
			return s.toolsMCPServe(r, call("x_y", `{}`), "", unloaded)
		}},
	}
	for _, keep := range []bool{true, false} {
		for _, c := range cases {
			res, rpcErr := c.ask(brandedAs(httptest.NewRequest("POST", ImageMCPPath, nil), keep))
			b, _ := json.Marshal(map[string]any{"result": res, "error": rpcErr})
			failed := strings.Contains(string(b), `"isError":true`) || rpcErr != nil && rpcErr["code"] != nil
			if !failed || anyMagpie(string(b)) {
				t.Errorf("keep %v: %s: %s", keep, c.name, b)
			}
		}
	}
	stop := gwtool.Gate()
	defer stop()
	for _, keep := range []bool{true, false} {
		res, _ := s.toolsMCPServe(brandedAs(httptest.NewRequest("POST", ToolsMCPPath, nil), keep), call("x_y", `{}`), "", served)
		if b, _ := json.Marshal(res); !strings.Contains(string(b), `"isError":true`) || anyMagpie(string(b)) {
			t.Errorf("keep %v: Plugin tools off: %s", keep, b)
		}
	}
}

// Under a brand, a turn sent to another magpie is still asked kept under
// magpie's own mark (KeepTurnHeader, peerUA), which the other takes only
// from a magpie: the second turn goes as its new input alone, as without
// a brand (TestRemoteMagpieSentTheNewInputAfterAKeptTurn).
func TestBrandRemoteMagpieKeepsTheTurn(t *testing.T) {
	withBrand(t, "tools")
	freshRemoteTurns(t)
	hop := &hopLog{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"resp_v1","object":"response","model":"m1","status":"completed","output":[{"type":"message","id":"msg_v1","role":"assistant","content":[{"type":"output_text","text":"answer 1"}]}],"usage":{"input_tokens":3,"output_tokens":1}}`)
	}))
	t.Cleanup(up.Close)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if err := provider.Save(provider.Provider{ID: "fake", Name: "Fake", Key: "k", Models: []string{"m1"}, Responses: up.URL + "/v1"}); err != nil {
		t.Fatal(err)
	}
	h := New().Handler()
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			b := hop.add(r)
			r.Body = io.NopCloser(strings.NewReader(string(b)))
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(remote.Close)
	if err := provider.Save(provider.Provider{ID: "office", Name: "Office", Preset: provider.RemoteMagpiePreset, Key: "rk", Models: []string{"fake/m1"},
		Chat: remote.URL + "/v1", Responses: remote.URL + "/v1", Anthropic: remote.URL}); err != nil {
		t.Fatal(err)
	}
	const ua = "codex_cli_rs/0.50.0"
	if rec := askHop(t, h, ua, storeFalseTurn("office/fake/m1", userAsks("hi")), nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "answer 1") {
		t.Fatalf("turn 1: %d %s", rec.Code, rec.Body.String())
	}
	if got := hop.header(0); got.Get(KeepTurnHeader) != "magpie/"+Version || got.Get("User-Agent") != "magpie/"+Version {
		t.Fatalf("the other magpie was asked with %q, %q", got.Get(KeepTurnHeader), got.Get("User-Agent"))
	}
}
