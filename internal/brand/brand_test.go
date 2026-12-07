package brand

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/testenv"
)

// The tests run in a home of their own, never the user's real files.
func TestMain(m *testing.M) { testenv.Main(m) }

// reread forgets the brand read and the brands used, so the next Name
// reads settings again.
func reread(t *testing.T) {
	mu.Lock()
	wasName, wasUsed := name, used
	name, used = "", nil
	mu.Unlock()
	_ = os.Remove(usedPath())
	t.Cleanup(func() {
		_ = os.Remove(usedPath())
		mu.Lock()
		name, used = wasName, wasUsed
		mu.Unlock()
	})
}

func TestBrandUnsetIsMagpie(t *testing.T) {
	reread(t)
	if err := settings.Save(settings.Settings{}); err != nil {
		t.Fatal(err)
	}
	if Name() != "magpie" || !IsDefault() || Legacy() != nil {
		t.Fatalf("name %q default %t legacy %v", Name(), IsDefault(), Legacy())
	}
}

func TestBrandReadFromSettings(t *testing.T) {
	reread(t)
	if err := settings.Save(settings.Settings{Brand: "tools"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = settings.Save(settings.Settings{}) })
	if Name() != "tools" || IsDefault() {
		t.Fatalf("name %q", Name())
	}
	if l := Legacy(); len(l) != 1 || l[0] != "magpie" {
		t.Fatalf("legacy %v", l)
	}
	if b := Both(); len(b) != 2 || b[0] != "tools" || b[1] != "magpie" {
		t.Fatalf("both %v", b)
	}
	// read once: a change takes effect when magpie starts again
	if err := settings.Save(settings.Settings{Brand: "other"}); err != nil {
		t.Fatal(err)
	}
	if Name() != "tools" {
		t.Fatalf("read again: %q", Name())
	}
}

// A brand that can't name an MCP server, a folder and a URL scheme alike
// is refused for Default, never used half-cleaned.
func TestBrandRefusedIsMagpie(t *testing.T) {
	for _, b := range []string{"Tools", "my tools", "my-tools", "my_tools", "1tools", "tools/..", "a234567890123456x", "工具"} {
		t.Run(b, func(t *testing.T) {
			reread(t)
			if err := settings.Save(settings.Settings{Brand: b}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = settings.Save(settings.Settings{}) })
			if Name() != "magpie" {
				t.Fatalf("%q read as %q", b, Name())
			}
		})
	}
	for _, b := range []string{"tools", "t", "a2", "a234567890123456"} {
		if !Valid(b) {
			t.Fatalf("%q refused", b)
		}
	}
}

func TestBrandSetForTest(t *testing.T) {
	undo := SetForTest("tools")
	if Name() != "tools" {
		t.Fatal(Name())
	}
	undo2 := SetForTest("")
	if Name() != "magpie" {
		t.Fatal(Name())
	}
	undo2()
	undo()
	if Name() == "tools" {
		t.Fatal("not put back")
	}
}

// A brand used before is still magpie's own under the next one, Default
// included: what a run left under "tools" is swept and filtered after
// the brand is unset again.
func TestBrandUsedBeforeIsLegacy(t *testing.T) {
	reread(t)
	if err := settings.Save(settings.Settings{Brand: "tools"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = settings.Save(settings.Settings{}) })
	if Name() != "tools" {
		t.Fatal(Name())
	}
	// the next start, with the brand unset
	mu.Lock()
	name, used = "", nil
	mu.Unlock()
	if err := settings.Save(settings.Settings{}); err != nil {
		t.Fatal(err)
	}
	if Name() != "magpie" || !slices.Equal(Legacy(), []string{"tools"}) {
		t.Fatalf("name %q legacy %v", Name(), Legacy())
	}
	// and the one after, under another brand
	mu.Lock()
	name, used = "", nil
	mu.Unlock()
	if err := settings.Save(settings.Settings{Brand: "acme"}); err != nil {
		t.Fatal(err)
	}
	if Name() != "acme" || !slices.Equal(Legacy(), []string{"magpie", "tools"}) {
		t.Fatalf("name %q legacy %v", Name(), Legacy())
	}
}

// settings.json there but unreadable leaves the brand unknown: Default
// for now, said so, and read again once it can be, never kept as the
// user's.
func TestBrandUnreadableSettingsIsUnknown(t *testing.T) {
	reread(t)
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("USERPROFILE", h)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(h, ".config"))
	if err := os.MkdirAll(settings.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings.Path(), []byte(`{"brand":"tools"`), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, ok := Checked(); ok || n != "magpie" {
		t.Fatalf("unreadable: %q %t", n, ok)
	}
	if err := os.WriteFile(settings.Path(), []byte(`{"brand":"tools"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, ok := Checked(); !ok || n != "tools" {
		t.Fatalf("read again: %q %t", n, ok)
	}
}

// Say puts the brand in each "magpie" of a name magpie gives itself, in
// the case it is written in, and leaves s as it is under Default, byte
// for byte (T-302). The catalog asks its model lists by it.
func TestBrandSayKeepsTheCase(t *testing.T) {
	cases := []struct{ in, want string }{
		{"magpie/0.1.9", "tools/0.1.9"},
		{"magpie-search/1", "tools-search/1"},
		{"Magpie", "Tools"},
		{"MAGPIE_ADDR", "TOOLS_ADDR"},
		{"Safari/537.36 magpie", "Safari/537.36 tools"},
		{"magpie's Settings, ~/.magpie and Magpie Browser", "tools's Settings, ~/.tools and Tools Browser"},
		{"no name here", "no name here"},
	}
	t.Cleanup(SetForTest(""))
	for _, c := range cases {
		if got := Say(c.in); got != c.in {
			t.Errorf("unset: Say(%q) = %q", c.in, got)
		}
	}
	if got := catalog.UserAgent(); got != "magpie" {
		t.Errorf("unset: the catalog asks as %q", got)
	}
	SetForTest("tools")
	for _, c := range cases {
		if got := Say(c.in); got != c.want {
			t.Errorf("Say(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := catalog.UserAgent(); got != "tools" {
		t.Errorf("the catalog asks as %q", got)
	}
}
