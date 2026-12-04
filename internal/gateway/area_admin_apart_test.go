package gateway

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/access"
)

// The area-admin routes (area_admin.go, Key.Role) and the management API
// (admin.go, Key.Admin) had one path and one field until the sync with
// the management API: each is the other's never. An area's or the
// console's key manages nothing of magpie's through the management API,
// from this computer or another; the owner's key that may manage magpie
// reaches no area-admin route, and still serves models.
func TestAreaAdminApartFromManagementAPI(t *testing.T) {
	do, console, reached := adminWorld(t)
	areaID, study := makeArea(t, do, console, "学习", "plan")

	for name, secret := range map[string]string{"area": study, "console": console} {
		for _, from := range []string{loopback, lanPeer} {
			for _, path := range []string{AdminPath + "providers", AdminPath + "gateway-keys", AdminPath + "keys"} {
				c, body := do("GET", path, from, secret, "")
				if c != http.StatusForbidden || !strings.Contains(body, AreaKeyCode) {
					t.Errorf("the %s key from %s on %s: %d %s, want 403 %s", name, from, path, c, body, AreaKeyCode)
				}
			}
		}
		if who, ok := access.Authenticate(secret); !ok || who.Admin != "" || who.Role == "" {
			t.Errorf("the %s key: %+v", name, who)
		}
	}

	secret, err := access.Update("add-key", access.Change{Name: "Automation"})
	if err != nil {
		t.Fatal(err)
	}
	keys, err := access.List()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(keys, func(k access.Key) bool { return k.Name == "Automation" })
	if i < 0 {
		t.Fatal("no Automation key")
	}
	if _, err := access.Update("admin-key", access.Change{Key: keys[i].ID, Admin: access.AdminAny}); err != nil {
		t.Fatal(err)
	}
	if who, _ := access.Authenticate(secret); who.Admin != access.AdminAny || who.Role != "" {
		t.Fatalf("the manager key: %+v", who)
	}
	n := 0
	for _, rs := range adminRoutes {
		for p := range rs {
			method, path, _ := strings.Cut(p, " ")
			path = strings.NewReplacer("{id}", areaID, "{sid}", "s1").Replace(path)
			for _, from := range []string{loopback, lanPeer} {
				c, body := do(method, path, from, secret, "{}")
				if c != http.StatusUnauthorized || !strings.Contains(body, adminKeyRequired) {
					t.Errorf("the manager key from %s on %s: %d %s, want 401 %s", from, p, c, body, adminKeyRequired)
				}
			}
			n++
		}
	}
	if n < 40 {
		t.Fatalf("only %d area-admin routes tried", n)
	}
	if reached.Load() != 0 {
		t.Fatalf("an upstream was reached %d times by an admin call", reached.Load())
	}
	if c, body := do("POST", "/v1/chat/completions", lanPeer, secret, `{"model":"plan/m1","messages":[{"role":"user","content":"hi"}]}`); c != http.StatusOK || !strings.Contains(body, `"choices"`) {
		t.Fatalf("the manager key's model call: %d %s", c, body)
	}
	if reached.Load() != 1 {
		t.Fatalf("the upstream was reached %d times", reached.Load())
	}
}
