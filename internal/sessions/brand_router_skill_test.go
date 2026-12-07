package sessions

import (
	"testing"

	"github.com/yetone/magpie/internal/brand"
)

// The skill router's skill is <brand>-skills under a brand (T-307): it,
// and magpie-skills from before, is the router, never a skill of its own,
// and a skill read through it is counted as that skill.
func TestBrandRouterSkill(t *testing.T) {
	t.Cleanup(brand.SetForTest("tools"))
	for _, n := range []string{"tools-skills", "magpie-skills"} {
		if !isRouterSkill(n) {
			t.Errorf("%s isn't the router", n)
		}
	}
	if isRouterSkill("other-skills") || isRouterSkill("tools") {
		t.Error("another skill is taken for the router")
	}
	if got := routedSkill("/h/.claude/skills/tools-skills/.skills/pdf/SKILL.md"); got != "pdf" {
		t.Errorf("read through tools-skills: %q", got)
	}
	if got := routedSkill("tools-skills/.skills/pdf/SKILL.md"); got != "" {
		t.Errorf("a path with no folder before the router: %q", got)
	}
}
