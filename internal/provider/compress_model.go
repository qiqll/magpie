package provider

import (
	"fmt"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/catalog"
)

// APIModelRef is a "provider/model" ref of an API key provider: the one
// whose key and base URL the compression of a foreign conversation goes
// through (settings.CompressModel, T-358). A subscription is refused: its
// token is for Claude Code, never for magpie's own asks.
func CheckAPIModel(ref string) error {
	return checkAPIModelIn(All(), ref)
}

// checkAPIModelIn is CheckAPIModel against ps, for a test of what it reads.
func checkAPIModelIn(ps []Provider, ref string) error {
	id, model, ok := strings.Cut(ref, "/")
	if !ok || id == "" || model == "" {
		return fmt.Errorf("%q is not a provider/model ref", ref)
	}
	for _, p := range ps {
		if p.ID != id {
			continue
		}
		if p.Account != nil {
			return fmt.Errorf("%s is a subscription, not a provider with an API key", p.Name)
		}
		if !hasAPIKey(p) {
			return fmt.Errorf("%s has no API key", p.Name)
		}
		if !p.On() {
			return fmt.Errorf("%s is turned off", p.Name)
		}
		if !slices.Contains(p.Models, model) {
			return fmt.Errorf("%s doesn't list %s", p.Name, model)
		}
		return nil
	}
	return fmt.Errorf("no provider %q", id)
}

// hasAPIKey is whether p has a key magpie may send a request with, its own
// or one of its keys'.
func hasAPIKey(p Provider) bool {
	if strings.TrimSpace(p.Key) != "" {
		return true
	}
	return slices.ContainsFunc(p.Keys, func(k KeyAccount) bool { return strings.TrimSpace(k.Key) != "" })
}

// CheapestAPIModel is the "provider/model" of the cheapest model an API key
// provider on this machine lists by its catalog price, for settings that
// need a cheap model of the user's own (the compression of a foreign
// conversation, T-358). On providers and keys alike; a subscription's
// models are none. Cheapest by input plus output, ties by ref; false when
// no priced model is there.
func CheapestAPIModel() (string, bool) {
	best, cost := "", 0.0
	for _, p := range All() {
		if p.Account != nil || !p.On() || !hasAPIKey(p) {
			continue
		}
		for _, m := range p.Models {
			pr, ok := catalog.PriceOf(p.ID, m)
			if !ok || pr.Input+pr.Output <= 0 {
				continue
			}
			if ref := p.ID + "/" + m; best == "" || pr.Input+pr.Output < cost || pr.Input+pr.Output == cost && ref < best {
				best, cost = ref, pr.Input+pr.Output
			}
		}
	}
	return best, best != ""
}
