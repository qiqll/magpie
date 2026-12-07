package library

import (
	"strings"

	"github.com/yetone/magpie/internal/gateway"
)

// Under a brand (T-307) an agent is given magpie's own servers, and the
// router, by the brand's names (gateway.OwnServerName): the Library keeps
// them as magpie-image, magpie-memory and HubEntry, and writes each
// agent's entry as tools-image, tools-memory and tools. What it wrote
// under the names before (Applied.MCP, a project's Wrote) is no server it
// gives now, so the next Sync takes it out where it put the new one, and
// an agent's entry of its own under either name stays its own. With brand
// unset each name is as it was.

// hubName is the name an agent is given the router's entry by.
func hubName() string { return gateway.OwnServerName(HubEntry) }

// isHubName is whether name is the router's entry, as an agent was given
// it under the brand or one used before it.
func isHubName(name string) bool { return gateway.OwnServerOf(name) == HubEntry }

// isHubEntry is whether an entry called name, at url, is the router's:
// HubEntry as before brand, or a name it was given under a brand at the
// router's address, never a server of the user's that a brand is called
// as.
func isHubEntry(name, url string) bool {
	return name == HubEntry || isHubName(name) && strings.Contains(url, gateway.HubMCPPath)
}

// givenAs is s as an agent is given it: one of magpie's own a copy named
// by the brand, any other s itself.
func givenAs(s *Server) *Server {
	n := gateway.OwnServerName(s.Name)
	if n == s.Name {
		return s
	}
	c := *s
	c.Name = n
	return &c
}

// givenServer is the Library's server that an agent's entry called name
// is, as magpie gives it now: nil when there is none, or when name is one
// of magpie's own under a brand no longer used.
func (l *Library) givenServer(name string) *Server {
	if s := l.server(name); s != nil && gateway.OwnServerName(s.Name) == name {
		return s
	}
	if own := gateway.OwnServerOf(name); own != "" {
		if s := l.server(own); s != nil && gateway.OwnServerName(s.Name) == name {
			return s
		}
	}
	return nil
}

// legacyEntry is whether name is one of magpie's own servers' (or the
// router's) as magpie gave an agent it under a brand used before, never
// a server of the user's own to find. Under the brand in use, or with
// none ever set, it is false.
func (l *Library) legacyEntry(name string, s *Server) bool {
	own := gateway.OwnServerOf(name)
	if own == "" || name == gateway.OwnServerName(own) {
		return false
	}
	if own == HubEntry {
		return s != nil && isHubEntry(name, s.URL)
	}
	return l.server(own) != nil
}
