package library

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/brand"
)

// The Library's MCP check names its client, and the skills market asks,
// under the brand's name, not magpie's (T-302); unset, both as before.
func TestBrandLibraryNamesItself(t *testing.T) {
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(brand.SetForTest(""))
	name := func() string { return initParams()["clientInfo"].(map[string]any)["name"].(string) }
	if _, err := getBy(srv.Client(), srv.URL, "application/json", 1<<10); err != nil {
		t.Fatal(err)
	}
	if name() != "magpie" || !strings.HasSuffix(ua, " Safari/537.36 magpie") {
		t.Fatalf("unset: client %q, asked as %q", name(), ua)
	}
	brand.SetForTest("tools")
	if _, err := getBy(srv.Client(), srv.URL, "application/json", 1<<10); err != nil {
		t.Fatal(err)
	}
	if name() != "tools" || !strings.HasSuffix(ua, " Safari/537.36 tools") || strings.Contains(ua, "magpie") {
		t.Fatalf("brand tools: client %q, asked as %q", name(), ua)
	}
}
