package claudebridge

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The helper answers initialize under the name the run's --mcp-config
// gives its server: magpie, or a brand's, told last (T-301); the rest of
// its arguments are read as before.
func TestHelperNamedByItsServer(t *testing.T) {
	for _, tc := range []struct {
		extra []string
		want  string
	}{{nil, "magpie"}, {[]string{"--name=tools"}, "tools"}} {
		dir := t.TempDir()
		toolsPath := filepath.Join(dir, "tools.json")
		callbackPath := filepath.Join(dir, "callback")
		listed := filepath.Join(dir, "listed")
		_ = os.WriteFile(toolsPath, []byte(`[]`), 0o600)
		_ = os.WriteFile(callbackPath, []byte("http://127.0.0.1:9/_magpie/claude-mcp/tok"), 0o600)
		inR, inW, _ := os.Pipe()
		outR, outW, _ := os.Pipe()
		oldIn, oldOut := os.Stdin, os.Stdout
		os.Stdin, os.Stdout = inR, outW
		t.Cleanup(func() { os.Stdin, os.Stdout = oldIn, oldOut; inW.Close() })
		done := make(chan error, 1)
		go func() { done <- RunMCP(append([]string{callbackPath, toolsPath, listed}, tc.extra...)); outW.Close() }()
		lines := make(chan map[string]any, 4)
		go func() {
			sc := bufio.NewScanner(outR)
			for sc.Scan() {
				var m map[string]any
				_ = json.Unmarshal(sc.Bytes(), &m)
				lines <- m
			}
			close(lines)
		}()
		_, _ = inW.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n" + `{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"))
		got := map[float64]map[string]any{}
		for len(got) < 2 {
			select {
			case m, ok := <-lines:
				if !ok {
					t.Fatalf("%v: the helper ended: %v", tc.extra, <-done)
				}
				id, _ := m["id"].(float64)
				got[id] = m
			case <-time.After(3 * time.Second):
				t.Fatalf("%v: no answer from the helper", tc.extra)
			}
		}
		info, _ := got[1]["result"].(map[string]any)["serverInfo"].(map[string]any)
		if info["name"] != tc.want {
			t.Errorf("%v: serverInfo %v, want %q", tc.extra, info, tc.want)
		}
		// the listed file is the third argument still
		deadline := time.Now().Add(3 * time.Second)
		for {
			if _, err := os.Stat(listed); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Errorf("%v: the listed file wasn't written", tc.extra)
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		inW.Close()
		<-done
		os.Stdin, os.Stdout = oldIn, oldOut
	}
}
