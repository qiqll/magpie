package claudetui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// pargsFor is `claude -p` arguments whose --mcp-config names magpie's
// tool server server, with extra after its four arguments.
func pargsFor(server string, extra ...string) []string {
	cfg, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{
		server: map[string]any{"command": "/bin/magpie", "args": append([]string{MCPCommand, "/t/callback", "/t/tools.json", "/t/listed"}, extra...)},
	}})
	return []string{"-p", "--model", "sonnet", "--tools", "", "--mcp-config", string(cfg), "--strict-mcp-config"}
}

// The interactive mode allows the tools of magpie's tool server under the
// name its --mcp-config gives it: a brand's run (T-301) was asked for
// each call, since mcp__magpie allowed none of mcp__tools__…. Its images
// go in a folder of the brand's name, and its listed file is read as
// before, the server's name argument after it.
func TestInteractiveAllowsTheServerAsNamed(t *testing.T) {
	allowed := func(args []string) []string {
		for i, a := range args {
			if a == "--allowedTools" && i+1 < len(args) {
				return strings.Split(args[i+1], ",")
			}
		}
		return nil
	}
	if got := allowed(interactiveArgs(pargsFor("magpie"))); !slices.Contains(got, "mcp__magpie") {
		t.Errorf("magpie's run allows %q", got)
	}
	got := allowed(interactiveArgs(pargsFor("tools", MCPNameArg+"tools")))
	if !slices.Contains(got, "mcp__tools") || slices.Contains(got, "mcp__magpie") {
		t.Errorf("a brand's run allows %q", got)
	}
	if s := mcpServer(pargsFor("tools", MCPNameArg+"tools")); s != "tools" {
		t.Errorf("server %q", s)
	}
	if s := mcpServer([]string{"-p"}); s != "magpie" {
		t.Errorf("no --mcp-config: server %q", s)
	}
	if l := mcpListed(pargsFor("tools", MCPNameArg+"tools")); l != "/t/listed" {
		t.Errorf("listed %q", l)
	}
	if l := mcpListed(pargsFor("magpie")); l != "/t/listed" {
		t.Errorf("magpie's listed %q", l)
	}
	if p := imagesPrefixOf("tools"); p != "tools-claude-images-" {
		t.Errorf("images %q", p)
	}
	if p := imagesPrefixOf("magpie"); p != imagesPrefix {
		t.Errorf("magpie's images %q", p)
	}
}

// A brand's image folders a killed helper left go as magpie's do, and
// magpie's from before the brand go too.
func TestDropLeftOfABrand(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	then := time.Now().Add(-imagesLeft - time.Minute)
	var old []string
	for _, prefix := range []string{imagesPrefix, imagesPrefixOf("tools")} {
		d := filepath.Join(tmp, prefix+"1-a")
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(d, then, then); err != nil {
			t.Fatal(err)
		}
		old = append(old, d)
	}
	dropLeft("tools")
	for _, d := range old {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("%s is still there (%v)", d, err)
		}
	}
}
