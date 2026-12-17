package gui

// A growth policy's conversations at once by plan type (T-366), through
// the page's own route: saved whole with the policy, read back in the
// state, and a value of 0, a negative or one past 100 refused with the
// plan named, nothing saved.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/settings"
)

func TestGrowthSessionsByPlanRoutes(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("USERPROFILE", h)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(h, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(h, ".cache"))
	post := func(path, body string) (int, settingsJSON) {
		t.Helper()
		rec := httptest.NewRecorder()
		Handler(nil, nil).ServeHTTP(rec, httptest.NewRequest("POST", path, strings.NewReader(body)))
		var s settingsJSON
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
				t.Fatal(err)
			}
		}
		return rec.Code, s
	}
	const saved = `{"policies":[{"id":"plans","name":"By plan","kind":"ramp","start":50,"days":30,"sessionsByPlan":{"pro":1,"max":2}}],"default":"plans"}`
	code, s := post("/api/settings/growth-policies", saved)
	if code != http.StatusOK {
		t.Fatalf("saved: %d", code)
	}
	var kept *settings.GrowthPolicy
	for i := range s.GrowthPolicyList {
		if s.GrowthPolicyList[i].ID == "plans" {
			kept = &s.GrowthPolicyList[i]
		}
	}
	if kept == nil || kept.SessionsByPlan["pro"] != 1 || kept.SessionsByPlan["max"] != 2 || kept.SessionsCap() != 0 {
		t.Fatalf("read back %+v", kept)
	}
	if kept.SessionsFor("codex", "pro") != 1 || kept.SessionsFor("codex", "free") != 0 {
		t.Fatalf("a plan it names, and one it doesn't: %+v", kept.SessionsByPlan)
	}
	// a value a typo makes is refused, the plan named, and nothing saved
	for _, c := range []struct {
		body string
		say  string
	}{
		{`{"policies":[{"id":"plans","name":"By plan","kind":"ramp","start":50,"days":30,"sessionsByPlan":{"pro":0}}],"default":"plans"}`, `"pro"`},
		{`{"policies":[{"id":"plans","name":"By plan","kind":"ramp","start":50,"days":30,"sessionsByPlan":{"pro":-2}}],"default":"plans"}`, `"pro"`},
		{`{"policies":[{"id":"plans","name":"By plan","kind":"ramp","start":50,"days":30,"sessionsByPlan":{"pro":101}}],"default":"plans"}`, `"pro"`},
	} {
		rec := httptest.NewRecorder()
		Handler(nil, nil).ServeHTTP(rec, httptest.NewRequest("POST", "/api/settings/growth-policies", strings.NewReader(c.body)))
		if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), c.say) {
			t.Errorf("took %s: %d %s", c.body, rec.Code, rec.Body.String())
		}
	}
	if g := settings.Load().GrowthInEffect(); g.SessionsFor("codex", "pro") != 1 {
		t.Fatalf("a refused save changed what is kept: %+v", g.SessionsByPlan)
	}
	// the page's preview takes a policy with caps by plan as it sends it
	code, _ = post("/api/growth/preview", `{"policy":{"id":"plans","name":"By plan","kind":"ramp","start":50,"days":30,"sessionsByPlan":{"pro":1}}}`)
	if code != http.StatusOK {
		t.Fatalf("preview: %d", code)
	}
}
