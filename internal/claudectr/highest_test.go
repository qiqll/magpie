package claudectr

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// A folder in tools/claude that isn't a three-part version is ranked, not
// a panic: claudecode.Better reads three numbers.
func TestToolsRankNamesThatArentVersions(t *testing.T) {
	tools := t.TempDir()
	claudeBuilds(t, tools, "2.1-copy", "2", "backup", claudecode.Highest)
	if v, err := newestClaude(tools); err != nil || v != claudecode.Highest {
		t.Fatalf("newestClaude = %q, %v", v, err)
	}
	keepNewest(filepath.Join(tools, "claude"), 2, claudecode.Better)
	if _, err := os.Stat(filepath.Join(tools, "claude", claudecode.Highest)); err != nil {
		t.Fatalf("Highest went: %v", err)
	}
}

// Containers left on a Claude Code over Highest are logged once a
// version, with what steps them back.
func TestOverHighestSaidOnce(t *testing.T) {
	var b bytes.Buffer
	log.SetOutput(&b)
	t.Cleanup(func() { log.SetOutput(os.Stderr); overSaid.v = "" })
	sayOverHighest("2.1.340")
	sayOverHighest("2.1.340")
	sayOverHighest("2.1.341")
	if n := strings.Count(b.String(), "magpie claude-ctr tools update"); n != 2 {
		t.Fatalf("said %d times:\n%s", n, b.String())
	}
}
