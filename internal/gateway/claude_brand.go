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
// client names it: the name the Library gives the client the router by
// (library.HubEntry under the brand, OwnServerName; T-307), not the
// bridge's.
func clientHubPrefix() string { return "mcp__" + OwnServerName(hubServerName) + "__" }

// clientHubName is the client's name of rest, a tool of magpie's MCP
// router the client named in its text but hasn't loaded: under the prefix
// its loaded router tools have (names, bridgeNames), the brand's or one
// used before, for a client not given the router under the brand yet;
// under clientHubPrefix when it has none loaded.
func clientHubName(names map[string]string, rest string) string {
	for _, b := range brand.Both() {
		p := "mcp__" + b + "__"
		for _, n := range names {
			if r, ok := strings.CutPrefix(n, p); ok && magpieServerTool(r) {
				return p + rest
			}
		}
	}
	return clientHubPrefix() + rest
}

// clientHubRest is name without the prefix of a tool of magpie's MCP
// router as the client names it, under the brand or one used before it
// (a client not yet given the router under the brand's name).
// Under a name other than magpie's, which a server of the user's own may
// have, only a router tool's <server>__<tool> is cut.
func clientHubRest(name string) (string, bool) {
	for _, b := range brand.Both() {
		if rest, ok := strings.CutPrefix(name, "mcp__"+b+"__"); ok && (b == brand.Default || magpieServerTool(rest)) {
			return rest, true
		}
	}
	return name, false
}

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
// result, which goes to Anthropic. Any model's search that magpie runs
// itself (searchRounds) is told the same, whatever the brand (T-302, T-324).
const bridgeSearchFailed = "search failed. Try again, or answer without it."

// shelfBrand is the brand the shelf's file is kept under: "" for
// magpie's, so the file is as it was before brand; false while the brand
// is unknown (brand.Checked), when the file is neither read nor removed.
func shelfBrand() (string, bool) {
	b, ok := brand.Checked()
	if b == brand.Default {
		b = ""
	}
	return b, ok
}
