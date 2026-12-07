package codexcat

import (
	"testing"

	"github.com/yetone/magpie/internal/brand"
	"github.com/yetone/magpie/internal/catalog"
)

// A model magpie adds to Codex's list says where it comes from as the
// brand's, which spawn_agent's description passes on to the vendor
// (T-307), and an entry made under magpie's name, or a brand used
// before, is still told from Codex's own.
func TestBrandViaInCodexModelList(t *testing.T) {
	t.Cleanup(brand.SetForTest(""))
	if via() != " via magpie" || withoutVia("GPT via magpie") != "GPT" {
		t.Fatalf("unset: %q", via())
	}
	brand.SetForTest("tools")
	if via() != " via tools" {
		t.Fatalf("brand tools: %q", via())
	}
	for _, d := range []string{"GPT via tools", "GPT via magpie"} {
		if withoutVia(d) != "GPT" {
			t.Errorf("%q kept its end: %q", d, withoutVia(d))
		}
		if !catalog.MagpieAdded("", "x", d) {
			t.Errorf("%q isn't told as magpie's", d)
		}
	}
	if catalog.MagpieAdded("", "x", "GPT via someone") {
		t.Error("another's entry is told as magpie's")
	}
}
