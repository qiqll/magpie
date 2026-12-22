package settings

import (
	"encoding/json"
	"testing"
)

// MixTiers reads the per-provider map, and the one switch it was before: a
// true in an older file is every provider on, a false none.
func TestMixTiersReadsTheOldSwitch(t *testing.T) {
	var s Settings
	if err := json.Unmarshal([]byte(`{"providerSharesMixTiers":true}`), &s); err != nil {
		t.Fatal(err)
	}
	if !s.ProviderSharesMixTiers.For("codex") || !s.ProviderSharesMixTiers.For("claude") || !s.ProviderSharesMixTiers.Any() {
		t.Fatalf("true: %v", s.ProviderSharesMixTiers)
	}
	if err := json.Unmarshal([]byte(`{"providerSharesMixTiers":false}`), &s); err != nil {
		t.Fatal(err)
	}
	if s.ProviderSharesMixTiers.Any() || s.ProviderSharesMixTiers.For("codex") {
		t.Fatalf("false: %v", s.ProviderSharesMixTiers)
	}
	if err := json.Unmarshal([]byte(`{"providerSharesMixTiers":{"codex":true}}`), &s); err != nil {
		t.Fatal(err)
	}
	if !s.ProviderSharesMixTiers.For("codex") || s.ProviderSharesMixTiers.For("claude") || s.ProviderSharesMixTiers.For("kimi") {
		t.Fatalf("one provider: %v", s.ProviderSharesMixTiers)
	}
	// one turned off under the old all-on switch stays off
	if err := json.Unmarshal([]byte(`{"providerSharesMixTiers":{"*":true,"codex":false}}`), &s); err != nil {
		t.Fatal(err)
	}
	if s.ProviderSharesMixTiers.For("codex") || !s.ProviderSharesMixTiers.For("claude") {
		t.Fatalf("all on but one: %v", s.ProviderSharesMixTiers)
	}
}
