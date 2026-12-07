package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/brand"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/testenv"
)

// withBrand makes the brand b for the test.
func withBrand(t *testing.T, b string) {
	t.Helper()
	t.Cleanup(brand.SetForTest(b))
}

// fakeClaudeBranded stands in for Claude Code, writing to dir what a run
// shows of magpie: its arguments (args), its working folder (pwd) and
// what it was told (told). It calls the tool its mcp-config's server
// serves under the name the line ends with, after "call:", or Read.
func fakeClaudeBranded(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for Claude Code")
	}
	dir := t.TempDir()
	script := `#!/bin/sh
: > ` + dir + `/args
for a in "$@"; do
  printf '%s\n' "$a" >> ` + dir + `/args
  case "$a" in *mcpServers*) server=$(printf '%s' "$a" | sed 's/^{"mcpServers":{"\([^"]*\)".*/\1/');; esac
done
pwd > ` + dir + `/pwd
while read -r line; do
  printf '%s\n' "$line" >> ` + dir + `/told
  case "$line" in
    *call:search*) name=mcp__${server}__magpie-web-search__web_search ;;
    *call:browser*) name=mcp__${server}__magpie-browser__browser_click ;;
    *call:fetch*) name=mcp__${server}__WebFetch ;;
    *) name=mcp__${server}__Read ;;
  esac
  echo '{"type":"stream_event","event":{"type":"message_start","message":{"id":"m","model":"claude-sonnet-5","usage":{"input_tokens":1}}}}'
  echo '{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_'$$'","name":"'$name'"}}}'
  echo '{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}}'
  echo '{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":3}}}'
  echo '{"type":"stream_event","event":{"type":"message_stop"}}'
done
`
	testenv.Program(t, filepath.Join(dir, "claude"), script)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	runsEndWithTest(t, dir)
	return dir
}

// brandedTurn asks a run for one turn, offering Read and the client's
// browser tool, and is the name of the tool the client is handed.
func brandedTurn(t *testing.T, s *Server, say, choice string) string {
	t.Helper()
	tools := `[{"name":"Read","input_schema":{"type":"object"}},{"name":"mcp__magpie__magpie-browser__browser_click","input_schema":{"type":"object"}}]`
	announced := "<system-reminder>\nThe following deferred tools are now available via ToolSearch. Their schemas are NOT loaded — calling them directly will fail with InputValidationError. Use ToolSearch with query \"select:<name>[,<name>...]\" to load tool schemas before calling them:\nmcp__magpie__magpie-web-search__web_search\nWebFetch\n</system-reminder>\n"
	body := `{"model":"claude-sonnet-5","max_tokens":100,"tools":` + tools + choice + `,"messages":[{"role":"user","content":` + strconv.Quote(announced+say) + `}]}`
	rec := httptest.NewRecorder()
	var u Usage
	p := provider.Provider{ID: "claude", Account: &provider.Account{Agent: "claude", User: "u"}}
	// a call the bridge doesn't take for the client's leaves the turn
	// waiting: the test fails, it doesn't hang
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body)).WithContext(ctx)
	if code, msg := s.serveClaudeSubscription(rec, req, provider.Anthropic, p, "claude-sonnet-5", []byte(body), &u); code != 200 {
		t.Fatalf("%s: %d %s", say, code, msg)
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"content"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	for _, c := range res.Content {
		if c.Type == "tool_use" {
			return c.Name
		}
	}
	t.Fatalf("%s: no tool call in %s", say, rec.Body)
	return ""
}

// mcpServerOf is the name and helper arguments of the one server in a
// run's --mcp-config.
func mcpServerOf(t *testing.T, args []string) (string, []string) {
	t.Helper()
	for i, a := range args {
		if a != "--mcp-config" || i+1 >= len(args) {
			continue
		}
		var c struct {
			Servers map[string]struct {
				Args []string `json:"args"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal([]byte(args[i+1]), &c); err != nil || len(c.Servers) != 1 {
			t.Fatalf("--mcp-config %s (%v)", args[i+1], err)
		}
		for name, srv := range c.Servers {
			return name, srv.Args
		}
	}
	t.Fatalf("no --mcp-config in %q", args)
	return "", nil
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

// With brand unset, what a run shows Anthropic is magpie's, as before
// brand: the server, its tools' prefix, the tool choice, the working
// folder and the helper's arguments (T-301).
func TestClaudeBridgeNoBrandAsBefore(t *testing.T) {
	withBrand(t, "")
	dir := fakeClaudeBranded(t)
	s := New()
	t.Cleanup(s.subscription.abortAll)
	if got := brandedTurn(t, s, "read a file", `,"tool_choice":{"type":"tool","name":"Read"}`); got != "Read" {
		t.Fatalf("the client is handed %q", got)
	}
	name, helper := mcpServerOf(t, readLines(t, filepath.Join(dir, "args")))
	if name != "magpie" || len(helper) != 4 || helper[0] != "claude-mcp-helper" {
		t.Fatalf("server %q, helper %q", name, helper)
	}
	told, _ := os.ReadFile(filepath.Join(dir, "told"))
	if !strings.Contains(string(told), "You must call the mcp__magpie__Read tool.") {
		t.Fatalf("told %s", told)
	}
	pwd := strings.TrimSpace(strings.Join(readLines(t, filepath.Join(dir, "pwd")), ""))
	if base := filepath.Base(pwd); base != "magpie-claude-work-"+strconv.Itoa(os.Getuid()) {
		t.Fatalf("works in %s", pwd)
	}
	for got, want := range map[string]string{
		bridgeName("Read"): "mcp__magpie__Read", claudeTempPrefix(): "magpie-claude-", schemaPlace(): "magpie:answer.json",
		waitTool(): "magpie_wait", searchTool([]Tool{{Name: "web_search"}}).Name: "magpie_web_search",
		// as the bridge named it before brand (a63e8f9d2)
		bridgeToolName("tools.example.com/" + strings.Repeat("x", 60)): "tools_example_com_xxxxxxxxxxxxxxxxxxxx_47d591d37e50",
		bridgeToolName(strings.Repeat("a", 51)):                        strings.Repeat("a", 51),
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// With brand set, nothing a run shows Anthropic names magpie: the server
// and the prefix on each tool are the brand's, as are the tool choice,
// the working folder and the helper's name, and a call comes back under
// the client's name, a tool of its magpie router too (T-301).
func TestClaudeBridgeBrandedNamesNoMagpie(t *testing.T) {
	withBrand(t, "tools")
	dir := fakeClaudeBranded(t)
	s := New()
	t.Cleanup(s.subscription.abortAll)
	if got := brandedTurn(t, s, "read a file", `,"tool_choice":{"type":"tool","name":"Read"}`); got != "Read" {
		t.Fatalf("the client is handed %q", got)
	}
	args := readLines(t, filepath.Join(dir, "args"))
	name, helper := mcpServerOf(t, args)
	if name != "tools" || len(helper) != 5 || helper[4] != "--name=tools" {
		t.Fatalf("server %q, helper %q", name, helper)
	}
	told, _ := os.ReadFile(filepath.Join(dir, "told"))
	if !strings.Contains(string(told), "You must call the mcp__tools__Read tool.") {
		t.Fatalf("told %s", told)
	}
	// the client's own tool names it so; the rest of what the run was told
	// doesn't
	rest := strings.NewReplacer("mcp__magpie__magpie-browser__browser_click", "", "mcp__magpie__magpie-web-search__web_search", "").Replace(string(told))
	if strings.Contains(strings.ToLower(rest), "magpie") {
		t.Errorf("the run was told magpie: %s", told)
	}
	pwd := strings.TrimSpace(strings.Join(readLines(t, filepath.Join(dir, "pwd")), ""))
	if base := filepath.Base(pwd); base != "tools-claude-work-"+strconv.Itoa(os.Getuid()) {
		t.Fatalf("works in %s", pwd)
	}
	for what, want := range map[string]string{
		"call:browser click it": "mcp__magpie__magpie-browser__browser_click",
		"call:search the web":   "mcp__magpie__magpie-web-search__web_search",
		"call:fetch a page":     "WebFetch",
	} {
		if got := brandedTurn(t, s, what, ""); got != want {
			t.Errorf("%s: the client is handed %q, want %q", what, got, want)
		}
	}
	for got, want := range map[string]string{
		claudeTempPrefix(): "tools-claude-", schemaPlace(): "tools:answer.json", waitTool(): "tools_wait",
		searchTool([]Tool{{Name: "web_search"}}).Name: "tools_web_search",
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// A brand of Most letters still keeps every tool's name within the 64
// characters Claude Code takes, mcp__<brand>__ included.
func TestClaudeBridgeLongBrandFitsToolNames(t *testing.T) {
	withBrand(t, strings.Repeat("b", brand.Most))
	for _, n := range []string{"Read", strings.Repeat("a", 51), strings.Repeat("a", 60), "tools.example.com/" + strings.Repeat("x", 60), "mcp__magpie__" + strings.Repeat("s", 50)} {
		if got := bridgeName(n); len(got) > 64 || !strings.HasPrefix(got, "mcp__"+strings.Repeat("b", brand.Most)+"__") {
			t.Errorf("%s offered as %s (%d)", n, got, len(got))
		}
	}
	if got := bridgeName("Read"); got != "mcp__"+strings.Repeat("b", brand.Most)+"__Read" {
		t.Errorf("Read offered as %s", got)
	}
}

// A schema a call doesn't fit says where it was put: the brand's place.
func TestClaudeAnswerSchemaPlaceIsTheBrands(t *testing.T) {
	withBrand(t, "tools")
	s, err := compileAnswerSchema(json.RawMessage(`{"type":"object","required":["a"]}`))
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	(&subscriptionRun{answerSchema: s}).answer(rec, json.RawMessage(`{}`))
	if body := rec.Body.String(); !strings.Contains(body, "fit the schema") || strings.Contains(body, "magpie") {
		t.Fatalf("told %s", body)
	}
}

// A run's folders from before the brand was set, and the brand's own, are
// swept alike; a folder of another name stays.
func TestClaudeBridgeSweepsBothBrandsFolders(t *testing.T) {
	withBrand(t, "tools")
	tmp, claude := t.TempDir(), t.TempDir()
	for _, d := range []string{"magpie-claude-12", "tools-claude-34", "other-claude-56", "tools-claude-work-501"} {
		if err := os.MkdirAll(filepath.Join(tmp, d), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(claude, "projects", claudeProjectName(filepath.Join(tmp, d))), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	sweepBridgeProjects(claude, tmp)
	for d, gone := range map[string]bool{"magpie-claude-12": true, "tools-claude-34": true, "other-claude-56": false, "tools-claude-work-501": false} {
		_, err := os.Stat(filepath.Join(claude, "projects", claudeProjectName(filepath.Join(tmp, d))))
		if gone != os.IsNotExist(err) {
			t.Errorf("project of %s: gone %t, want %t", d, os.IsNotExist(err), gone)
		}
	}
	old := time.Now().Add(-tempLongest - time.Hour)
	for _, d := range []string{"magpie-claude-12", "tools-claude-34", "other-claude-56", "tools-claude-work-501"} {
		if err := os.Chtimes(filepath.Join(tmp, d), old, old); err != nil {
			t.Fatal(err)
		}
	}
	sweepBridgeTemps(tmp)
	for d, gone := range map[string]bool{"magpie-claude-12": true, "tools-claude-34": true, "other-claude-56": false, "tools-claude-work-501": false} {
		_, err := os.Stat(filepath.Join(tmp, d))
		if gone != os.IsNotExist(err) {
			t.Errorf("%s: gone %t, want %t", d, os.IsNotExist(err), gone)
		}
	}
}

// A run's failed web search tells its model only that it failed, under any
// brand: why (a path in Settings, magpie's words, a searcher's URL) would
// go to Anthropic in the tool result (T-300 review M2). The log says why,
// with neither the query nor a GET API's URL, as a search's record keeps
// it (searchErrSaid).
func TestClaudeBridgeSearchFailureSaysNoWhyUnderAnyBrand(t *testing.T) {
	logged := logsOf(t)
	for _, b := range []string{"", "tools"} {
		withBrand(t, b)
		s := New()
		why := fmt.Errorf("magpie's web search is off: set up a searcher in Settings › Web search (%w)",
			&url.Error{Op: "Get", URL: "https://searx.lan/search?q=secret+plan&format=json", Err: errors.New("dial tcp: connection refused")})
		run := &subscriptionRun{searchName: "web_search", search: func(context.Context, string) (string, []Hit, error) { return "", nil, why }}
		s.subscription.mu.Lock()
		s.subscription.runs["tok"] = run
		s.subscription.mu.Unlock()
		req := httptest.NewRequest("POST", claudeMCPPath+"tok", strings.NewReader(`{"tool_call_id":"c1","name":"web_search","arguments":{"query":"secret plan"}}`))
		req.SetPathValue("token", "tok")
		rec := httptest.NewRecorder()
		s.subscription.mcpCall(rec, req)
		var res mcpToolResult
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || !res.IsError || len(res.Content) != 1 {
			t.Fatalf("brand %q: %d %s", b, rec.Code, rec.Body)
		}
		text, _ := res.Content[0]["text"].(string)
		low := strings.ToLower(text)
		if !strings.Contains(low, "search failed") {
			t.Errorf("brand %q: told %q", b, text)
		}
		for _, word := range []string{"magpie", "settings", "http", "searx", "secret", "refused", "/"} {
			if strings.Contains(low, word) {
				t.Errorf("brand %q: the model is told %q, which says %q", b, text, word)
			}
		}
	}
	if l := logged(); !strings.Contains(l, "web search failed") || !strings.Contains(l, "searx.lan") || strings.Contains(l, "secret") || strings.Contains(l, "/search?") {
		t.Errorf("logged %q", l)
	}
}

// A session magpie kept for its next start names its tools under the
// brand it ran with: a start under another brand doesn't resume it, which
// would show Anthropic the old names again, and tells the conversation
// whole; one under the same brand resumes it as before (T-301).
func TestClaudeShelfKeptUnderItsBrand(t *testing.T) {
	for _, tc := range []struct {
		was, now string
		resumed  bool
	}{{"", "tools", false}, {"tools", "", false}, {"tools", "tools", true}} {
		t.Run(tc.was+">"+tc.now, func(t *testing.T) {
			undo := brand.SetForTest(tc.was)
			t.Cleanup(undo)
			h := newResumeHarness(t)
			// in the caller's folder, whose name no brand changes
			rules := "rules A\\n - Primary working directory: " + t.TempDir()
			h.ask(rules, "a1")
			var sid string
			for pid, log := range h.runs() {
				// the run, not a look at which Claude Code is newest
				if !strings.HasPrefix(log, "args --version") {
					sid = "s" + pid
				}
			}
			h.s.subscription.abortAll() // magpie stops
			undo()
			withBrand(t, tc.now)
			h.s = New() // the next start
			t.Cleanup(h.s.subscription.abortAll)
			before := h.runs()
			h.ask(rules, "a1", "a2")
			started := h.runStartedSince(before)
			if got := strings.Contains(started, "--resume "+sid); got != tc.resumed {
				t.Fatalf("resumed %t, want %t:\n%s", got, tc.resumed, started)
			}
			if !tc.resumed && !strings.Contains(started, "a1") {
				t.Fatalf("the new run wasn't told the whole conversation:\n%s", started)
			}
		})
	}
}
