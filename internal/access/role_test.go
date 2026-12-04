package access

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/settings"
)

// Admin keys are kept last: a key added, issued or moved goes before
// them, so the window's list of gateway keys alone has each key where the
// store has it. An admin key itself isn't moved.
func TestRoleKeysStayLast(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := Update("add-key", Change{Name: "A"}); err != nil {
		t.Fatal(err)
	}
	admin, _, err := AddAdmin(RoleArea, "ar_1", "Area admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Update("add-key", Change{Name: "B"}); err != nil {
		t.Fatal(err)
	}
	keys, _ := List()
	if len(keys) != 3 || keys[1].Name != "B" || keys[2].ID != admin.ID {
		t.Fatal("a key added after an admin key:", names(keys))
	}
	if _, err := Update("move-key", Change{Key: keys[0].ID, Index: ptr(2)}); err == nil {
		t.Fatal("a key moved past the admin keys")
	}
	if _, err := Update("move-key", Change{Key: keys[0].ID, Index: ptr(1)}); err != nil {
		t.Fatal(err)
	}
	if _, err := Update("move-key", Change{Key: admin.ID, Index: ptr(0)}); err == nil {
		t.Fatal("an admin key moved")
	}
	keys, _ = List()
	if names(keys) != "B,A,Area admin" {
		t.Fatal("order:", names(keys))
	}
	if _, err := Update("rotate-key", Change{Key: admin.ID, Secret: "my-own-value-123"}); err == nil {
		t.Fatal("an admin key given a value of the user's own")
	}
	if who, ok := Authenticate(mustCopy(t, admin.ID)); !ok || who.Role != RoleArea || who.Area != "ar_1" || !who.ReadOnly || len(who.Accounts) != 1 {
		t.Fatal("the admin key's caller:", who, ok)
	}
}

func names(keys []Key) string {
	s := ""
	for i, k := range keys {
		if i > 0 {
			s += ","
		}
		s += k.Name
	}
	return s
}

func mustCopy(t *testing.T, id string) string {
	t.Helper()
	s, err := Update("copy-key", Change{Key: id})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func ptr[T any](v T) *T { return &v }

// Sharing's default key, made or migrated, goes before the admin keys,
// and is the key sharing names: never an admin key given a new value
// (its admin locked out) or handed out as sharing's.
func TestSharingKeyNeverARoleKey(t *testing.T) {
	check := func(t *testing.T, admin Key, secret string) {
		t.Helper()
		keys, _ := List()
		last := keys[len(keys)-1]
		if last.ID != admin.ID || last.LAN || mustCopy(t, admin.ID) != secret {
			t.Fatalf("the admin key changed: %+v", last)
		}
		s := settings.Load()
		i := slices.IndexFunc(keys, func(k Key) bool { return k.ID == s.LANKeyID })
		if i < 0 || keys[i].Role != "" || !keys[i].LAN || i != len(keys)-2 || mustCopy(t, keys[i].ID) == "" {
			t.Fatalf("sharing's key is %d of %s", i, names(keys))
		}
	}
	t.Run("made", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		admin, secret, err := AddAdmin(RoleArea, "ar_1", "Area admin")
		if err != nil {
			t.Fatal(err)
		}
		if err := ConfigureLAN(true, false); err != nil {
			t.Fatal(err)
		}
		check(t, admin, secret)
	})
	t.Run("migrated", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		admin, secret, err := AddAdmin(RoleConsole, "", "Console")
		if err != nil {
			t.Fatal(err)
		}
		if err := settings.Save(settings.Settings{LAN: true, LANKey: "sk-magpie-fixture-legacy"}); err != nil {
			t.Fatal(err)
		}
		if err := MigrateLegacyLANKey(); err != nil {
			t.Fatal(err)
		}
		check(t, admin, secret)
	})
}

// A role written as "admin" before the management API took that name
// (a caller-keys.json from before the sync with it) is read as the role
// it is, never as a management level: the console's and an area's keys
// keep their routes, and neither manages magpie.
func TestRoleWrittenAsAdminIsMoved(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	old := `[
 {"id":"k1","name":"Mine","secret":"mp_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
 {"id":"k2","name":"Area admin","secret":"mp_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","readOnly":true,"accounts":["-/-"],"mcp":["-"],"admin":"area","area":"ar_1"},
 {"id":"k3","name":"Console","secret":"mp_cccccccccccccccccccccccccccccccc","readOnly":true,"accounts":["-/-"],"mcp":["-"],"admin":"console"}
]`
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	for secret, role := range map[string]string{
		"mp_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb": RoleArea,
		"mp_cccccccccccccccccccccccccccccccc": RoleConsole,
		"mp_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": "",
	} {
		who, ok := Authenticate(secret)
		if !ok || who.Role != role || who.Admin != "" {
			t.Fatalf("%s: role %q admin %q ok %v, want role %q and no admin", secret[:4], who.Role, who.Admin, ok, role)
		}
	}
	keys, err := List()
	if err != nil {
		t.Fatal(err)
	}
	if k := keys[2]; k.Role != RoleConsole || k.Admin != "" || firstAdmin(keys) != 1 {
		t.Fatalf("listed: %+v, role keys start at %d", k, firstAdmin(keys))
	}
	// a write keeps it as a role, and reading that again changes nothing
	if _, err := Update("rename-key", Change{Key: "k3", Name: "Console 2"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"admin"`) || strings.Count(string(b), `"role"`) != 2 {
		t.Fatalf("written: %s", b)
	}
	if who, ok := Authenticate("mp_cccccccccccccccccccccccccccccccc"); !ok || who.Role != RoleConsole || who.Admin != "" {
		t.Fatal("after a write:", who, ok)
	}
}

// A role key can't be given the management API: it is read-only, and its
// actions are its own few.
func TestRoleKeyNeverAdmin(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	for _, role := range []string{RoleArea, RoleConsole} {
		k, secret, err := AddAdmin(role, "ar_1", role)
		if err != nil {
			t.Fatal(err)
		}
		for _, level := range []string{"local", "any"} {
			if _, err := Update("admin-key", Change{Key: k.ID, Admin: level}); err == nil {
				t.Fatalf("%s key given admin %s", role, level)
			}
		}
		if who, _ := Authenticate(secret); who.Admin != "" || who.Role != role {
			t.Fatalf("%s key: %+v", role, who)
		}
	}
}
