package library

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/brand"
)

// Under a brand (T-307), the next Sync gives an agent magpie's own server
// under the brand's name in place of magpie's: the old entry goes, none is
// there twice, the user's own entry stays, and the rule that turns one of
// its tools off moves with it while the user's own rules stay. With the
// brand unset again it goes back.
func TestBrandRenamesMagpiesServersOnSync(t *testing.T) {
	h := sandbox(t)
	t.Cleanup(brand.SetForTest(""))
	claude := filepath.Join(h, ".claude.json")
	write(t, claude, `{"mcpServers": {"mine": {"command": "x"}}}`)
	settingsAt := filepath.Join(h, ".claude", "settings.json")
	write(t, settingsAt, `{"permissions": {"deny": ["Bash(rm:*)"], "allow": ["mcp__magpie-memory__a"]}}`)
	mem := fakeStdio(t, "ok", nil)
	mem.Name, mem.Args, mem.Agents, mem.DisabledTools = memoryServerName, []string{"mcp", "memory"}, []string{"claude"}, []string{"b"}
	ok(t)(SaveServer("", *mem))

	names := func() []string {
		t.Helper()
		e, err := targetByID("claude").MCP.entries()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for k := range e {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	perms := func() (deny, allow []string) {
		t.Helper()
		var doc struct {
			Permissions struct{ Deny, Allow []string }
		}
		if err := json.Unmarshal([]byte(read(t, settingsAt)), &doc); err != nil {
			t.Fatal(err)
		}
		return doc.Permissions.Deny, doc.Permissions.Allow
	}
	check := func(server string) {
		t.Helper()
		if got, want := names(), slices.Sorted(slices.Values([]string{"mine", server})); !slices.Equal(got, want) {
			t.Fatalf("claude's servers %v, want %v\n%s", got, want, read(t, claude))
		}
		deny, allow := perms()
		if !slices.Equal(deny, []string{"Bash(rm:*)", "mcp__" + server + "__b"}) {
			t.Fatalf("deny %v: the user's rule and magpie's for %s's b", deny, server)
		}
		if !slices.Equal(allow, []string{"mcp__magpie-memory__a"}) {
			t.Fatalf("the user's own allow rule changed: %v", allow)
		}
		if a := lib(t).Applied["claude"]; !slices.Equal(a.MCP, []string{server}) {
			t.Fatalf("recorded as written: %v", a.MCP)
		}
	}
	check("magpie-memory")

	brand.SetForTest("tools")
	for range 2 {
		ok(t)(Sync())
		check("tools-memory")
	}
	if strings.Contains(read(t, claude), "magpie") {
		t.Fatalf("magpie's name is still in claude's servers:\n%s", read(t, claude))
	}

	brand.SetForTest("")
	ok(t)(Sync())
	check("magpie-memory")
}

// With the router on, an agent's one entry is the brand's name, and the
// one written as magpie before goes; an entry of the agent's own under
// the brand's name is left alone, and the agent keeps its servers.
func TestBrandRenamesTheRouterEntry(t *testing.T) {
	h := hubSandbox(t)
	t.Cleanup(brand.SetForTest(""))
	claude := filepath.Join(h, ".claude.json")
	write(t, claude, `{"mcpServers": {"mine": {"command": "x"}}}`)
	codex := filepath.Join(h, ".codex/config.toml")
	write(t, codex, "[mcp_servers.tools]\ncommand = \"their-own\"\n")
	ok(t)(SaveServer("", Server{Name: "fs", Transport: "stdio", Command: "npx", Args: []string{"-y", "fs"}, Agents: []string{"claude", "codex"}}))
	ok(t)(SetMCPHub(true))
	entries := func(id string) map[string]map[string]any {
		t.Helper()
		e, err := targetByID(id).MCP.entries()
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	if e := entries("claude"); e["magpie"] == nil || e["tools"] != nil || e["fs"] != nil {
		t.Fatalf("unset: %s", read(t, claude))
	}

	brand.SetForTest("tools")
	ok(t)(Sync())
	e := entries("claude")
	if e["magpie"] != nil || e["tools"] == nil || e["mine"] == nil || len(e) != 2 {
		t.Fatalf("brand tools: %s", read(t, claude))
	}
	if HubLink, _ := HubLink("vscode"); !strings.Contains(HubLink, "%22tools%22") {
		t.Errorf("the install link names the router %s", HubLink)
	}
	// codex has a tools of its own: left as it is, its servers kept
	if c := entries("codex"); c["tools"]["command"] != "their-own" || c["fs"] == nil || c["magpie"] != nil {
		t.Fatalf("codex: %s", read(t, codex))
	}
}

// magpie's part of an agent's instructions file is written between the
// brand's lines, and a part between magpie's lines from before is taken
// as magpie's: one part, the user's text kept.
func TestBrandInstructionsPartLines(t *testing.T) {
	h := sandbox(t)
	t.Cleanup(brand.SetForTest(""))
	codex := filepath.Join(h, ".codex/AGENTS.md")
	shared := "Use tabs."
	ok(t)(SaveInstructions(InstructionsChange{Shared: &shared, Agents: []string{"codex"}}))
	if s := read(t, codex); s != blockBegin+"\nUse tabs.\n"+blockEnd+"\n" {
		t.Fatalf("unset: %q", s)
	}
	write(t, codex, "# Mine\n\n"+read(t, codex))

	brand.SetForTest("tools")
	ok(t)(Sync())
	want := "# Mine\n\n<!-- tools:begin · written by tools from its Library -->\nUse tabs.\n<!-- tools:end -->\n"
	if s := read(t, codex); s != want {
		t.Fatalf("brand tools:\n%q\nwant\n%q", s, want)
	}
	ok(t)(Sync())
	if s := read(t, codex); s != want {
		t.Fatalf("a second sync: %q", s)
	}
	// the text changed: one part, between the brand's lines
	shared = "Use spaces."
	ok(t)(SaveInstructions(InstructionsChange{Shared: &shared, Agents: []string{"codex"}}))
	if s := read(t, codex); strings.Contains(s, "magpie") || strings.Count(s, ":begin") != 1 || !strings.Contains(s, "Use spaces.") || strings.Contains(s, "Use tabs.") {
		t.Fatalf("changed under the brand: %q", s)
	}
	// split, own and markersOut know both brands' lines
	mixed := blockBegin + "\nold\n" + blockEnd + "\n\nmine\n"
	if before, block, _, ok := split(mixed); !ok || block != "old" || before != "" {
		t.Fatalf("magpie's part not found under the brand: %q", block)
	}
	if got := own(mixed); got != "mine" {
		t.Fatalf("own = %q", got)
	}
	if got := markersOut("<!-- magpie:end --> <!-- tools:end -->"); strings.Contains(got, "<!-- magpie:") || strings.Contains(got, "<!-- tools:") {
		t.Fatalf("markersOut left a line: %q", got)
	}
}

// The skill router's one skill is the brand's, and the one magpie gave
// as magpie-skills before goes; the SKILL.md names it so.
func TestBrandSkillRouterName(t *testing.T) {
	h := sandbox(t)
	t.Cleanup(brand.SetForTest(""))
	src := filepath.Join(h, "src")
	skill(t, filepath.Join(src, "pdf"), "pdf", "Read PDFs")
	ok(t)(InstallSkills(src, []string{"pdf"}, []string{"claude"}))
	dir := filepath.Join(h, ".claude", "skills")
	ok(t)(SetSkillRouter(true))
	if !routerOurs(filepath.Join(dir, RouterSkill)) {
		t.Fatal("unset: no magpie-skills")
	}

	brand.SetForTest("tools")
	ok(t)(Sync())
	if _, err := os.Lstat(filepath.Join(dir, RouterSkill)); err == nil {
		t.Fatal("magpie-skills is still there")
	}
	md := read(t, filepath.Join(dir, "tools-skills", "SKILL.md"))
	if !strings.Contains(md, "name: tools-skills\n") || !strings.Contains(md, "/tools-skills/.skills/pdf/SKILL.md") || strings.Contains(md, "magpie-skills") {
		t.Fatalf("tools-skills' SKILL.md:\n%s", md)
	}
}

// An entry of the agent's own under the name the brand gives one of
// magpie's own servers is the agent's: left as it is, and said, while
// magpie's entry under its old name goes.
func TestBrandLeavesTheAgentsOwnEntryOfThatName(t *testing.T) {
	h := sandbox(t)
	t.Cleanup(brand.SetForTest(""))
	claude := filepath.Join(h, ".claude.json")
	write(t, claude, `{"mcpServers": {"tools-memory": {"command": "mine"}}}`)
	mem := fakeStdio(t, "ok", nil)
	mem.Name, mem.Args, mem.Agents = memoryServerName, []string{"mcp", "memory"}, []string{"claude"}
	ok(t)(SaveServer("", *mem))

	brand.SetForTest("tools")
	r, err := Sync()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(r.Problems, func(p Problem) bool { return p.Agent == "claude" && strings.Contains(p.Error, "tools-memory") }) {
		t.Errorf("not said: %+v", r.Problems)
	}
	e, err := targetByID("claude").MCP.entries()
	if err != nil {
		t.Fatal(err)
	}
	if e["tools-memory"]["command"] != "mine" || e["magpie-memory"] != nil {
		t.Fatalf("claude: %s", read(t, claude))
	}
}
