package gateway

import (
	"strings"

	"github.com/yetone/magpie/internal/brand"
	"github.com/yetone/magpie/internal/claudetui"
)

// The bridge's names Anthropic sees, by brand (T-301): its MCP server's,
// the prefix that puts on each tool, and the folders its runs work and
// write in. With brand unset they are magpie's, byte for byte as before.

// clientHubPrefix is the prefix of a tool of magpie's MCP router as the
// client names it (library.HubEntry, "magpie"): the client's name, not
// the bridge's, whatever the brand.
const clientHubPrefix = "mcp__magpie__"

// bridgeServer is the name of a run's MCP server in its --mcp-config,
// which Claude Code puts before each of its tools (bridgePrefix).
func bridgeServer() string { return brand.Name() }

// helperArgs are the MCP helper's arguments in a run's --mcp-config: a
// brand's run tells it the name it serves under (claudetui.MCPNameArg).
func helperArgs(callback, tools, listed string) []string {
	args := []string{claudetui.MCPCommand, callback, tools, listed}
	if !brand.IsDefault() {
		args = append(args, claudetui.MCPNameArg+bridgeServer())
	}
	return args
}

// bridgePrefix is what Claude Code names the run's tools by: mcp__, the
// server, __.
func bridgePrefix() string { return "mcp__" + bridgeServer() + "__" }

// bridgeToolMost is how long a tool's name may be after bridgePrefix:
// Claude Code takes an MCP tool's whole name in 64 characters.
func bridgeToolMost() int { return 64 - len(bridgePrefix()) }

// cutBridgePrefix is name without the run's server prefix, and whether it
// had one: the brand's, or, for what a run left from before it was set
// (an interactive run's transcript), magpie's.
func cutBridgePrefix(name string) (string, bool) {
	for _, b := range brand.Both() {
		if rest, ok := strings.CutPrefix(name, "mcp__"+b+"__"); ok {
			return rest, true
		}
	}
	return "", false
}

// claudeTempPrefix starts the name of a run's own folder in the temp
// folder (os.MkdirTemp), where Claude Code works when it has no other.
func claudeTempPrefix() string { return brand.Name() + "-claude-" }

// claudeTempPrefixes are the prefixes a run's folders may have, those
// made before brand was set too, for the sweeps that remove them.
func claudeTempPrefixes() []string {
	var out []string
	for _, b := range brand.Both() {
		out = append(out, b+"-claude-")
	}
	return out
}

// schemaPlace is where an answer's schema is put for its checks, which
// the reasons a call doesn't fit name.
func schemaPlace() string { return brand.Name() + ":answer.json" }

// bridgeSearchFailed is what a run's model is told of a web search that
// failed, whatever the brand: the reason is in the log, never in the tool
// result, which goes to Anthropic.
const bridgeSearchFailed = "search failed. Try again, or answer without it."

// shelfBrand is the brand the shelf's file is kept under: "" for
// magpie's, so the file is as it was before brand.
func shelfBrand() string {
	if brand.IsDefault() {
		return ""
	}
	return brand.Name()
}
