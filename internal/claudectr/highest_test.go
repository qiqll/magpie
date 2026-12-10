package claudectr

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yetone/magpie/internal/claudecode"
)

// claudeBuilds puts a Claude Code of each version in tools' claude folder.
func claudeBuilds(t *testing.T, tools string, vs ...string) {
	t.Helper()
	for _, v := range vs {
		dir := filepath.Join(tools, "claude", v)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// A container runs claudecode.Highest over a newer Claude Code in the
// tools folder, whose tap isn't loaded, and a newer one only when it is
// the only one there.
func TestNewestClaudeTakesHighestOverANewerOne(t *testing.T) {
	tools := t.TempDir()
	claudeBuilds(t, tools, "2.1.340")
	if v, err := newestClaude(tools); err != nil || v != "2.1.340" {
		t.Fatalf("alone: newestClaude = %q, %v", v, err)
	}
	claudeBuilds(t, tools, claudecode.Highest, "2.1.300")
	if v, err := newestClaude(tools); err != nil || v != claudecode.Highest {
		t.Fatalf("newestClaude = %q, %v; want %s", v, err, claudecode.Highest)
	}
}

// After tools update steps back to Highest from two newer builds, the
// two kept are Highest and the newest of the others: Highest isn't the
// one removed.
func TestToolsKeepHighestOverNewerOnes(t *testing.T) {
	tools := t.TempDir()
	claudeBuilds(t, tools, "2.1.339", "2.1.340", claudecode.Highest)
	keepNewest(filepath.Join(tools, "claude"), 2, claudecode.Better)
	ents, _ := os.ReadDir(filepath.Join(tools, "claude"))
	var kept []string
	for _, e := range ents {
		kept = append(kept, e.Name())
	}
	slices.Sort(kept)
	if want := []string{claudecode.Highest, "2.1.340"}; !slices.Equal(kept, want) {
		t.Fatalf("kept %v; want %v", kept, want)
	}
	if v, err := newestClaude(tools); err != nil || v != claudecode.Highest {
		t.Fatalf("newestClaude = %q, %v", v, err)
	}
}
