package provider

// The compression of a foreign conversation asks an API key provider's
// model, never a subscription's (settings.CompressModel, T-358).

import (
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/testenv"
)

func TestCheckAPIModel(t *testing.T) {
	testenv.SetHome(t, t.TempDir())
	ps := []Provider{
		{ID: "probe", Name: "Probe", Chat: "https://example.invalid/v1", Key: "k", Models: []string{"cheap", "big"}},
		{ID: "nokey", Name: "No key", Chat: "https://example.invalid/v1", Models: []string{"m"}},
		{ID: "claude", Name: "Claude", Account: &Account{Agent: "claude", User: "a@example.com"}, Models: []string{"m"}},
		{ID: "off", Name: "Off", Chat: "https://example.invalid/v1", Key: "k", Off: true, Models: []string{"m"}},
	}
	for _, c := range []struct {
		ref  string
		want string // "" for a ref magpie may ask
	}{
		{"probe/cheap", ""},
		{"probe/missing", "doesn't list"},
		{"claude/m", "subscription"},
		{"nokey/m", "no API key"},
		{"off/m", "turned off"},
		{"nowhere/m", "no provider"},
		{"cheap", "not a provider/model ref"},
		{"", "not a provider/model ref"},
	} {
		err := checkAPIModelIn(ps, c.ref)
		if c.want == "" {
			if err != nil {
				t.Fatalf("%q refused: %v", c.ref, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%q: %v, want %q", c.ref, err, c.want)
		}
	}
}
