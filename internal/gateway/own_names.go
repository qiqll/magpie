package gateway

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/brand"
)

// The names magpie's own MCP servers are given to agents by, by brand
// (T-307): the Library keeps them as magpie-image, magpie-memory and the
// rest, and the router as magpie, and an agent is given each, and the
// router names each one's tools, as the brand's ("tools-image",
// "tools"). With brand unset they are as they were, byte for byte.

// ownServerNames are the names the Library keeps magpie's own servers
// under: the router's (library.HubEntry) and each server's of its own.
var ownServerNames = []string{
	hubServerName, imageServerName, "magpie-browser", "magpie-web-search", "magpie-vision",
	memoryServerName, sessionsServerName, "magpie-tools", artifactsServerName,
}

// OwnServerName is name as an agent is given it: one of magpie's own
// servers' named by the brand, magpie's part of it said as the brand's;
// any other name as it is.
func OwnServerName(name string) string {
	if !slices.Contains(ownServerNames, name) {
		return name
	}
	return brand.Name() + strings.TrimPrefix(name, brand.Default)
}

// OwnServerOf is the name the Library keeps one of magpie's own servers
// under, for name, the server as an agent was given it under the brand or
// one used before it (brand.Both): "" when name is no such server's.
func OwnServerOf(name string) string {
	for _, b := range brand.Both() {
		if rest, ok := strings.CutPrefix(name, b); ok {
			if own := brand.Default + rest; slices.Contains(ownServerNames, own) {
				return own
			}
		}
	}
	return ""
}

// ownSaid is what one of magpie's own servers answers initialize or
// tools/list with, under a brand: magpie's name in its title, its
// instructions and each tool's title and description said as the brand's
// (brand.Say), and its serverInfo name the one an agent is given it by.
// With brand unset, or a result that isn't JSON, it is result.
func ownSaid(result any) any {
	if brand.IsDefault() {
		return result
	}
	b, err := json.Marshal(result)
	if err != nil {
		return result
	}
	var v any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber() // a number goes back as it came
	if d.Decode(&v) != nil {
		return result
	}
	return ownSaidIn(v, "")
}

// ownKeptWords are magpie's name where it does something, which the brand
// can't stand for: its site, its command, its variables and its folder.
var ownKeptWords = []string{"usemagpie.ai", "magpie mcp ", "MAGPIE_", ".magpie"}

// sayOwn is s, words of magpie's own, with magpie's name said as the
// brand's (brand.Say) but where it does something (ownKeptWords).
func sayOwn(s string) string {
	if brand.IsDefault() || !strings.Contains(strings.ToLower(s), brand.Default) {
		return s
	}
	var kept []string
	for _, w := range ownKeptWords {
		if strings.Contains(s, w) {
			s = strings.ReplaceAll(s, w, "\x00"+strconv.Itoa(len(kept))+"\x00")
			kept = append(kept, w)
		}
	}
	s = brand.Say(s)
	for i, w := range kept {
		s = strings.ReplaceAll(s, "\x00"+strconv.Itoa(i)+"\x00", w)
	}
	return s
}

// OwnSaid is ownSaid, for magpie's own servers it runs as commands
// (`magpie mcp image`).
func OwnSaid(result any) any { return ownSaid(result) }

func ownSaidIn(v any, key string) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if key == "serverInfo" && k == "name" {
				if s, ok := e.(string); ok {
					x[k] = OwnServerName(s)
				}
				continue
			}
			x[k] = ownSaidIn(e, k)
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = ownSaidIn(e, key)
		}
		return x
	case string:
		switch key {
		case "title", "description", "instructions":
			return sayOwn(x)
		}
	}
	return v
}
