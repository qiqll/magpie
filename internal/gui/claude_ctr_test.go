package gui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/magpie/internal/claudectr"
)

// The Claude Code editor's containers row reads /api/claude/containers,
// and only when /api/claude/mode says claude-containers.json turns them
// on (or can't be read): a machine without the file asks docker nothing.
func TestClaudeCtrContainersRoute(t *testing.T) {
	sandboxHome(t)
	mux := http.NewServeMux()
	claudeCtrRoutes(mux)
	get := func(path string, out any) int {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if out != nil && w.Code == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code
	}
	mode := func() bool {
		var m struct{ Ctr bool }
		b, _ := json.Marshal(claudeModeJSON())
		_ = json.Unmarshal(b, &m)
		return m.Ctr
	}
	var s claudectr.Status
	if code := get("/api/claude/containers", &s); code != 200 || s.On || len(s.Accounts) != 0 || mode() {
		t.Fatalf("no file: %d %+v, ctr %v", code, s, mode())
	}
	off := false
	if err := claudectr.Save(claudectr.Config{Enabled: true, Accounts: map[string]claudectr.Spec{"b@x.io": {Enabled: &off}}}); err != nil {
		t.Fatal(err)
	}
	if code := get("/api/claude/containers", &s); code != 200 || !s.On || len(s.Accounts) != 1 || s.Accounts[0].Email != "b@x.io" || s.Accounts[0].Container != "" || !mode() {
		t.Fatalf("on: %d %+v, ctr %v", code, s, mode())
	}
	if err := os.WriteFile(claudectr.Path(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := get("/api/claude/containers", nil); code == 200 || !mode() {
		t.Fatalf("a file that can't be read: %d, ctr %v", code, mode())
	}
	_ = os.Remove(filepath.Clean(claudectr.Path()))
}
