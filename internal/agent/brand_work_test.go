package agent

import (
	"encoding/json"
	"testing"

	"github.com/yetone/magpie/internal/brand"
)

// With a brand set (T-301) the bridge works in <brand>-claude-work, and its
// prompts there are magpie's own, as are those it left in magpie's folder
// before the brand; a folder of the user's that only starts so is theirs.
func TestBrandsWorkFolderIsMagpies(t *testing.T) {
	t.Cleanup(brand.SetForTest("tools"))
	for project, ours := range map[string]bool{
		"/tmp/tools-claude-work-1000/":                          true,
		"C:/Users/me/AppData/Local/Temp/tools-claude-work":      true,
		"/private/var/folders/xz/T/magpie-claude-work-501":      true,
		"/mnt/c/Users/me/AppData/Local/Temp/magpie-claude-work": true,
		"/Users/me/tools-claude-workshop":                       false,
		"/Users/me/other-claude-work":                           false,
	} {
		p, _ := json.Marshal(project)
		if got := inMagpieWork(map[string]json.RawMessage{"project": p}); got != ours {
			t.Errorf("%s: magpie's %t, want %t", project, got, ours)
		}
	}
}
