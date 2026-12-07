package mcpauth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/magpie/internal/brand"
)

// An MCP server and its sign-in are told the brand, not magpie, under a
// brand (T-302): the initialize discover asks with names the client by
// it, and a dynamic registration's client_name is it, with no
// client_uri of magpie's. Unset, both are as before.
func TestBrandNamesTheMCPClient(t *testing.T) {
	var mu sync.Mutex
	bodies := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies[r.URL.Path] = string(b)
		mu.Unlock()
		if r.URL.Path == "/register" {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"client_id":"c1"}`)
			return
		}
		http.Error(w, "no", 404)
	}))
	t.Cleanup(srv.Close)
	ask := func() (string, string) {
		t.Helper()
		mu.Lock()
		clear(bodies)
		mu.Unlock()
		discover(context.Background(), srv.URL+"/mcp")
		if _, _, _, err := register(context.Background(), meta{RegisterURL: srv.URL + "/register"}, "http://127.0.0.1:1/callback"); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		return bodies["/mcp"], bodies["/register"]
	}
	t.Cleanup(brand.SetForTest(""))
	init, reg := ask()
	if !strings.Contains(init, `"clientInfo":{"name":"magpie","version":"1"}`) ||
		!strings.Contains(reg, `"client_name":"Magpie"`) || !strings.Contains(reg, `"client_uri":"https://usemagpie.ai"`) {
		t.Fatalf("unset: %s\n%s", init, reg)
	}
	brand.SetForTest("tools")
	init, reg = ask()
	if !strings.Contains(init, `"clientInfo":{"name":"tools","version":"1"}`) || !strings.Contains(reg, `"client_name":"Tools"`) ||
		strings.Contains(strings.ToLower(init+reg), "magpie") {
		t.Fatalf("brand tools: %s\n%s", init, reg)
	}
}
