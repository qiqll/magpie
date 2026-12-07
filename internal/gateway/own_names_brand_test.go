package gateway

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/brand"
)

// Under a brand (T-307) magpie's own servers, and the router, are given by
// the brand's names, and a name given under a brand used before is still
// theirs; any other server's name is as it is. Unset, every name is.
func TestBrandOwnServerNames(t *testing.T) {
	t.Cleanup(brand.SetForTest(""))
	for _, n := range ownServerNames {
		if OwnServerName(n) != n || OwnServerOf(n) != n {
			t.Fatalf("unset: %s given as %s, read back as %s", n, OwnServerName(n), OwnServerOf(n))
		}
	}
	brand.SetForTest("tools")
	for n, want := range map[string]string{"magpie": "tools", "magpie-image": "tools-image", "magpie-web-search": "tools-web-search", "magpie-artifacts": "tools-artifacts", "github": "github", "magpie-mine": "magpie-mine"} {
		if got := OwnServerName(n); got != want {
			t.Errorf("%s given as %s, want %s", n, got, want)
		}
	}
	for n, want := range map[string]string{"tools": "magpie", "tools-image": "magpie-image", "magpie-image": "magpie-image", "magpie": "magpie", "tools-mine": "", "github": "", "toolsimage": ""} {
		if got := OwnServerOf(n); got != want {
			t.Errorf("%s read back as %q, want %q", n, got, want)
		}
	}
}

// One of magpie's own servers names itself, and says magpie's name, as
// the brand's in what initialize and tools/list answer; unset, as before.
func TestBrandOwnMCPServerSaysTheBrand(t *testing.T) {
	fresh(t)
	t.Cleanup(brand.SetForTest(""))
	h := lanGuard(New().Handler())
	ask := func(body string) string {
		t.Helper()
		w := mcpPostTo(h, VisionMCPPath, here, body)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`
	if b := ask(init); !strings.Contains(b, `"name":"magpie-vision"`) || !strings.Contains(b, "Magpie Image Recognition") {
		t.Fatalf("unset: %s", b)
	}
	brand.SetForTest("tools")
	b := ask(init)
	if !strings.Contains(b, `"name":"tools-vision"`) || !strings.Contains(b, "Tools Image Recognition") || anyMagpie(b) {
		t.Fatalf("brand tools, initialize: %s", b)
	}
	if b := ask(toolsList); anyMagpie(b) || !strings.Contains(b, visionMCPTool) {
		t.Fatalf("brand tools, tools/list: %s", b)
	}
}

// The router names itself, and each tool of magpie's own servers behind
// it, by the brand, says no magpie in its instructions, and runs a call
// by the brand's name, or by magpie's from a list made before, on the
// server the Library keeps under magpie's name.
func TestBrandHubNamesOwnServers(t *testing.T) {
	fresh(t)
	t.Cleanup(brand.SetForTest("tools"))
	f := &fakeHub{on: true, tools: map[string][]HubTool{
		"claude": {
			{Server: "magpie-image", Tool: "generate_image", Spec: hubSpec("generate_image")},
			{Server: "github", Tool: "create_issue", Spec: hubSpec("create_issue")},
		},
	}, servers: map[string][]HubServer{"claude": {
		{Name: "magpie-image", Title: "Tools Image", About: "Draws images.", Tools: []HubToolNote{{Name: "generate_image"}}, Known: true},
		{Name: "github", Tools: []HubToolNote{{Name: "create_issue"}}, Known: true},
	}}}
	// a server's title is as it says itself (ownSaid at its own end)
	withHub(t, f)
	h := lanGuard(New().Handler())
	init := hubPost(h, "claude", here, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`).Body.String()
	if !strings.Contains(init, `"name":"tools"`) || anyMagpie(init) || !strings.Contains(init, "tools-image") {
		t.Fatalf("initialize: %s", init)
	}
	m := readMCP(t, hubPost(h, "claude", here, toolsList))
	var names []string
	for _, x := range m.Result.Tools {
		names = append(names, x.Name)
	}
	if !slices.Contains(names, "tools-image__generate_image") || !slices.Contains(names, "github__create_issue") || slices.ContainsFunc(names, anyMagpie) {
		t.Fatalf("tools: %v", names)
	}
	if HubToolName("magpie-image", "x") != "tools-image__x" || HubToolName("github", "x") != "github__x" {
		t.Fatalf("HubToolName: %s", HubToolName("magpie-image", "x"))
	}
	for _, name := range []string{"tools-image__generate_image", "magpie-image__generate_image"} {
		call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + name + `","arguments":{"q":"x"}}}`
		if w := hubPost(h, "claude", here, call); !strings.Contains(w.Body.String(), "ran magpie-image generate_image") {
			t.Fatalf("%s: %s", name, w.Body.String())
		}
	}
}

// Under a brand an image's description doesn't name the model that made
// it (B4); a resumed Claude Code's allowed tools, and the router's tools
// the bridge cuts, are named as the Library gives them.
func TestBrandDescriberAndClientNames(t *testing.T) {
	t.Cleanup(brand.SetForTest(""))
	if describedBy("openai/gpt-5-mini") != "openai/gpt-5-mini" {
		t.Fatal("unset: the describer isn't named")
	}
	if !slices.Contains(sendTools(), "mcp__magpie-artifacts") || !slices.Contains(sendTools(), "mcp__magpie__publish_artifact") {
		t.Fatalf("unset: %v", sendTools())
	}
	if bridgeToolName("mcp__magpie__github__x") != "github__x" {
		t.Fatalf("unset: %s", bridgeToolName("mcp__magpie__github__x"))
	}
	brand.SetForTest("tools")
	if d := describedBy("openai/gpt-5-mini"); strings.Contains(d, "gpt") {
		t.Fatalf("brand tools: %s", d)
	}
	if b, _ := json.Marshal(sendTools()); anyMagpie(string(b)) || !slices.Contains(sendTools(), "mcp__tools-artifacts") || !slices.Contains(sendTools(), "mcp__tools__publish_artifact") {
		t.Fatalf("brand tools: %s", b)
	}
	if clientHubPrefix() != "mcp__tools__" {
		t.Fatalf("client prefix %s", clientHubPrefix())
	}
	// a deferred router tool goes back under the prefix the client's
	// loaded ones have: the brand's once synced, magpie's before
	for want, names := range map[string]map[string]string{
		"mcp__tools__tools-web-search__web_search":  {"tools-browser__x": "mcp__tools__tools-browser__x"},
		"mcp__magpie__tools-web-search__web_search": {"magpie-browser__x": "mcp__magpie__magpie-browser__x"},
		"mcp__tools__tools-web-search__web_search ": nil,
	} {
		if got := clientHubName(names, "tools-web-search__web_search"); got != strings.TrimSpace(want) {
			t.Errorf("handed back as %s, want %s", got, want)
		}
	}
	for _, n := range []string{"mcp__tools__github__x", "mcp__magpie__github__x"} {
		if got := bridgeToolName(n); got != "github__x" {
			t.Errorf("%s offered as %s", n, got)
		}
	}
}

// Under a brand, what magpie's own servers say keeps magpie's name where
// it does something (its command, site, variables, folder), and a tool of
// a server of the user's called as the brand is no router tool to cut.
func TestBrandKeepsWhatDoesSomething(t *testing.T) {
	t.Cleanup(brand.SetForTest("tools"))
	got := sayOwn("Run magpie mcp memory, or see usemagpie.ai, MAGPIE_PUBLIC_URL and ~/.magpie: magpie's Magpie Memory.")
	if want := "Run magpie mcp memory, or see usemagpie.ai, MAGPIE_PUBLIC_URL and ~/.magpie: tools's Tools Memory."; got != want {
		t.Fatalf("said %q, want %q", got, want)
	}
	if rest, ok := clientHubRest("mcp__tools__search"); ok {
		t.Errorf("the user's own tools server's search cut to %q", rest)
	}
	if rest, ok := clientHubRest("mcp__tools__tools-image__x"); !ok || rest != "tools-image__x" {
		t.Errorf("the router's tool cut to %q", rest)
	}
	if rest, ok := clientHubRest("mcp__magpie__Read"); !ok || rest != "Read" {
		t.Errorf("magpie's prefix is cut as before brand: %q", rest)
	}
}
