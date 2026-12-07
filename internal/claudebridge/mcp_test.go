package claudebridge

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A call's answer that brings new tools (the client loaded one with Claude
// Code's ToolSearch) has the helper tell Claude Code its tools changed, and
// is given only once Claude Code listed them again: its next request then
// offers the tool, as Claude Code 2.1 does with a list_changed mid-turn.
func TestNewToolsListedBeforeTheAnswer(t *testing.T) {
	cb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": []map[string]any{{"type": "text", "text": "Tool WebFetch is loaded and can be called now."}},
			"tools": []map[string]any{
				{"name": "ToolSearch", "inputSchema": map[string]any{"type": "object"}},
				{"name": "WebFetch", "inputSchema": map[string]any{"type": "object"}},
			},
		})
	}))
	defer cb.Close()
	dir := t.TempDir()
	toolsPath := filepath.Join(dir, "tools.json")
	os.WriteFile(toolsPath, []byte(`[{"name":"ToolSearch","inputSchema":{"type":"object"}}]`), 0o600)

	inR, inW, _ := os.Pipe()
	outR, outW, _ := os.Pipe()
	oldIn, oldOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = inR, outW
	defer func() { os.Stdin, os.Stdout = oldIn, oldOut }()
	// handed the callback as magpie hands it: in a file (#1546)
	callbackPath := filepath.Join(dir, "callback")
	os.WriteFile(callbackPath, []byte(cb.URL+"/_magpie/claude-mcp/tok"), 0o600)
	go func() { _ = RunMCP([]string{callbackPath, toolsPath}); outW.Close() }()
	lines := make(chan map[string]any, 16)
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			var m map[string]any
			_ = json.Unmarshal(sc.Bytes(), &m)
			lines <- m
		}
		close(lines)
	}()
	send := func(s string) { inW.Write([]byte(s + "\n")) }
	next := func() map[string]any {
		t.Helper()
		select {
		case m := <-lines:
			return m
		case <-time.After(3 * time.Second):
			t.Fatal("no message from the helper")
			return nil
		}
	}

	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	caps, _ := next()["result"].(map[string]any)["capabilities"].(map[string]any)["tools"].(map[string]any)
	if caps["listChanged"] != true {
		t.Errorf("tools capability = %v, no listChanged", caps)
	}
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ToolSearch","arguments":{"query":"select:WebFetch"},"_meta":{"claudecode/toolUseId":"toolu_1"}}}`)
	if m := next(); m["method"] != "notifications/tools/list_changed" {
		t.Fatalf("first after the call = %v, not list_changed", m)
	}
	select {
	case m := <-lines:
		t.Fatalf("answered before the tools were listed again: %v", m)
	case <-time.After(200 * time.Millisecond):
	}
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	list := next()
	if list["id"] != float64(3) {
		t.Fatalf("expected the tools/list answer first, got %v", list)
	}
	if tools := list["result"].(map[string]any)["tools"].([]any); len(tools) != 2 {
		t.Fatalf("tools listed = %v", tools)
	}
	if m := next(); m["id"] != float64(2) || m["result"] == nil {
		t.Fatalf("call answer = %v", m)
	}
	inW.Close()
}

// Told a file for it, the helper writes it once it has answered Claude
// Code's tools/list, and not before: the interactive mode's first message
// waits for it (claudetui.MCPCommand; MinhuWang on X).
func TestToolsListedFileWritten(t *testing.T) {
	dir := t.TempDir()
	toolsPath := filepath.Join(dir, "tools.json")
	os.WriteFile(toolsPath, []byte(`[{"name":"read","inputSchema":{"type":"object"}}]`), 0o600)
	listed := filepath.Join(dir, "listed")
	inR, inW, _ := os.Pipe()
	outR, outW, _ := os.Pipe()
	oldIn, oldOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = inR, outW
	defer func() { os.Stdin, os.Stdout = oldIn, oldOut }()
	ended := make(chan error, 1)
	go func() { ended <- RunMCP([]string{"http://127.0.0.1:9/x", toolsPath, listed}); outW.Close() }()
	sc := bufio.NewScanner(outR)
	next := func() map[string]any {
		t.Helper()
		got := make(chan map[string]any, 1)
		go func() {
			var m map[string]any
			if sc.Scan() {
				_ = json.Unmarshal(sc.Bytes(), &m)
			}
			got <- m
		}()
		select {
		case m := <-got:
			return m
		case err := <-ended:
			t.Fatalf("the helper ended: %v", err)
		case <-time.After(3 * time.Second):
			t.Fatal("no message from the helper")
		}
		return nil
	}
	inW.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n"))
	next()
	if _, err := os.Stat(listed); err == nil {
		t.Fatal("written before the tools were listed")
	}
	inW.Write([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"))
	if m := next(); m["id"] != float64(2) {
		t.Fatalf("tools/list answered %v", m)
	}
	for by := time.Now().Add(3 * time.Second); ; {
		if _, err := os.Stat(listed); err == nil {
			break
		}
		if time.Now().After(by) {
			t.Fatal("the listed file wasn't written")
		}
		time.Sleep(10 * time.Millisecond)
	}
	inW.Close()
}

// A call the helper can't hand over is told to the model as the call's
// result, which its vendor reads. Neither the callback's URL (its run's
// token and the gateway's path in it) nor a refusal on the way (the
// gateway's guard names the app and its address) is in what it is told,
// and only a call that never left is said not to have run: one cut after
// its POST may have reached the client.
func TestUndeliveredCallTellsNoAddress(t *testing.T) {
	// a listener that reads the call and drops it, held for the test so
	// its port goes to nothing else
	dropping, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer dropping.Close()
	go func() {
		for {
			c, err := dropping.Accept()
			if err != nil {
				return
			}
			_, _ = c.Read(make([]byte, 4096))
			c.Close()
		}
	}()
	answering := func(status int, body string) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}))
		t.Cleanup(s.Close)
		return s.URL
	}
	const token = "c2VjcmV0LXJ1bi10b2tlbi0xMjM0NTY3ODkw"
	for _, tc := range []struct{ name, base, want string }{
		// port 9 (discard) has no listener, as TestToolsListedFileWritten has it
		{"unreachable", "http://127.0.0.1:9", callUndelivered},
		{"dropped after the call", "http://" + dropping.Addr().String(), callUnknown},
		{"guard refused", answering(http.StatusForbidden, "magpie isn't shared on the local network; call http://127.0.0.1:3425"), callForbidden},
		{"run ended", answering(http.StatusGone, "the agent's run ended"), callEnded},
		{"unreadable answer", answering(http.StatusOK, "<html>magpie</html>"), callUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			toolsPath := filepath.Join(dir, "tools.json")
			os.WriteFile(toolsPath, []byte(`[{"name":"read","inputSchema":{"type":"object"}}]`), 0o600)
			callbackPath := filepath.Join(dir, "callback")
			os.WriteFile(callbackPath, []byte(tc.base+"/_magpie/claude-mcp/"+token), 0o600)
			inR, inW, _ := os.Pipe()
			outR, outW, _ := os.Pipe()
			errR, errW, _ := os.Pipe()
			t.Cleanup(func() { inR.Close(); outR.Close(); errR.Close() })
			oldIn, oldOut, oldErr := os.Stdin, os.Stdout, os.Stderr
			os.Stdin, os.Stdout, os.Stderr = inR, outW, errW
			defer func() { os.Stdin, os.Stdout, os.Stderr = oldIn, oldOut, oldErr }()
			logged := make(chan string, 1)
			go func() { b, _ := io.ReadAll(errR); logged <- string(b) }()
			ended := make(chan struct{})
			go func() { _ = RunMCP([]string{callbackPath, toolsPath}); outW.Close(); errW.Close(); close(ended) }()
			got := make(chan map[string]any, 1)
			go func() {
				sc := bufio.NewScanner(outR)
				for sc.Scan() {
					var m map[string]any
					if json.Unmarshal(sc.Bytes(), &m) == nil && m["id"] == float64(7) {
						got <- m
						return
					}
				}
			}()
			inW.Write([]byte(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"read","arguments":{}}}` + "\n"))
			var m map[string]any
			select {
			case m = <-got:
			case <-time.After(5 * time.Second):
				t.Fatal("no answer from the helper")
			}
			inW.Close()
			<-ended
			e, _ := m["error"].(map[string]any)
			msg, _ := e["message"].(string)
			if msg != tc.want {
				t.Fatalf("error = %q, want %q", msg, tc.want)
			}
			for _, leak := range []string{token, "claude-mcp", "magpie", "127.0.0.1", strings.TrimPrefix(tc.base, "http://")} {
				if strings.Contains(strings.ToLower(msg), strings.ToLower(leak)) {
					t.Errorf("error told to the model names %q: %q", leak, msg)
				}
			}
			if log := <-logged; !strings.Contains(log, "tool callback") {
				t.Errorf("the detail wasn't logged to stderr: %q", log)
			}
		})
	}
}
