// Package claudebridge contains the small stdio MCP helper used by magpie's
// Claude Subscription bridge. The helper is launched by the genuine Claude
// Code binary; tool execution is handed back to the parent magpie process.
package claudebridge

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"
)

type tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type callbackRequest struct {
	ToolCallID string          `json:"tool_call_id"`
	Name       string          `json:"name"`
	Arguments  json.RawMessage `json:"arguments"`
}

type callbackResponse struct {
	Content any  `json:"content"`
	IsError bool `json:"is_error,omitempty"`
	// Tools, when set, replace the tools offered: the client loaded one
	// mid-turn (Claude Code's ToolSearch)
	Tools []tool `json:"tools,omitempty"`
}

// listWait is how long a call's answer waits for Claude Code to list the
// tools again, once told they changed.
var listWait = 5 * time.Second

// What the model is told of a call the helper couldn't hand over or whose
// answer it couldn't read. It goes upstream as the call's result, so it
// names no address, path, token or app. Only a call that never left (its
// dial failed) is said not to have run: a connection lost after the POST
// (a gateway restart or handover mid-call) may have reached the client,
// which runs the tool, and a model told to try again would run it twice.
const (
	callUndelivered = "The tool call could not be delivered; it was not run. Try again."
	callUnknown     = "The tool call's outcome is unknown; check its effect before calling it again."
	callUnreadable  = "The tool call could not be read; check its arguments."
	callEnded       = "This tool session has ended; do not call its tools again."
	callTooLarge    = "The tool call's input is too large."
	callForbidden   = "Tool calls are not permitted here."
	callRefused     = "The tool call was refused (HTTP %d)."
)

// undelivered is what the model is told of a callback POST that failed.
func undelivered(err error) string {
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return callUndelivered
	}
	return callUnknown
}

// refused is what the model is told of a callback the gateway answered
// with status: the gateway's own reason (an ended run, a bad call) as a
// neutral sentence, since its words name the run and the app.
func refused(status int) string {
	switch status {
	case http.StatusBadRequest:
		return callUnreadable
	case http.StatusNotFound, http.StatusGone:
		return callEnded
	case http.StatusRequestEntityTooLarge:
		return callTooLarge
	case http.StatusUnauthorized, http.StatusForbidden:
		return callForbidden
	}
	return fmt.Sprintf(callRefused, status)
}

// clip is at most the first 512 bytes of a refusal's body, for the log.
func clip(b []byte) []byte {
	if len(b) > 512 {
		return append(b[:512:512], "…"...)
	}
	return b
}

// RunMCP runs the hidden stdio MCP subprocess. args are callback URL and tools
// JSON path, and for Claude Code's interactive mode a file written once
// Claude Code has listed the tools, which its first message waits for
// (claudetui.MCPCommand); or, for an agent whose MCP servers are set once for every run
// (Grok), MAGPIE_MCP_CALLBACK and MAGPIE_MCP_TOOLS in the environment it
// hands down. It intentionally implements only the MCP methods Claude Code needs.
func RunMCP(args []string) error {
	if len(args) == 0 && os.Getenv("MAGPIE_MCP_CALLBACK") != "" {
		args = []string{os.Getenv("MAGPIE_MCP_CALLBACK"), os.Getenv("MAGPIE_MCP_TOOLS")}
	}
	// a brand's run names the server other than magpie, last
	// (claudetui.MCPNameArg, T-301)
	server := "magpie"
	if n := len(args); n > 0 {
		if name, ok := strings.CutPrefix(args[n-1], "--name="); ok && name != "" {
			server, args = name, args[:n-1]
		}
	}
	if len(args) != 2 && len(args) != 3 {
		return errors.New("claude MCP helper expects callback URL and tools file")
	}
	callbackURL, toolsPath := args[0], args[1]
	var listedOnce sync.Once
	listedFile := func() {}
	if len(args) == 3 {
		listedFile = func() {
			listedOnce.Do(func() { _ = os.WriteFile(args[2], nil, 0o600) })
		}
	}
	if !strings.HasPrefix(callbackURL, "http://") && !strings.HasPrefix(callbackURL, "https://") {
		// the file magpie wrote it in, which keeps its token off the
		// command line
		b, err := os.ReadFile(callbackURL)
		if err != nil {
			return err
		}
		callbackURL = strings.TrimSpace(string(b))
	}
	b, err := os.ReadFile(toolsPath)
	if err != nil {
		return err
	}
	var tools []tool
	if err := json.Unmarshal(b, &tools); err != nil {
		return fmt.Errorf("read MCP tools: %w", err)
	}

	// a tools/call intentionally blocks until the agent returns its result.
	// The callback is magpie on this computer, never through a proxy: the
	// agent hands down the *_PROXY magpie gave it for its vendor, and a
	// gateway on a LAN or Tailscale address isn't in its NO_PROXY, so the
	// call went to the proxy, which reset it or couldn't reach back, and
	// the tool call never reached the run (#2440).
	direct := http.DefaultTransport.(*http.Transport).Clone()
	direct.Proxy = nil
	client := &http.Client{Transport: direct}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64<<10), 16<<20)
	enc := json.NewEncoder(os.Stdout)
	var outMu sync.Mutex
	respond := func(v any) {
		outMu.Lock()
		_ = enc.Encode(v)
		outMu.Unlock()
	}
	// listed is closed by the next tools/list, once the tools changed
	var toolsMu sync.Mutex
	var listed chan struct{}
	retool := func(next []tool) {
		toolsMu.Lock()
		if reflect.DeepEqual(next, tools) {
			toolsMu.Unlock()
			return
		}
		tools = next
		done := make(chan struct{})
		listed = done
		toolsMu.Unlock()
		respond(map[string]any{"jsonrpc": "2.0", "method": "notifications/tools/list_changed"})
		select {
		case <-done:
		case <-time.After(listWait):
		}
	}

	for in.Scan() {
		var req rpcRequest
		if json.Unmarshal(in.Bytes(), &req) != nil {
			continue
		}
		// Notifications have no id and must not receive a response.
		if len(req.ID) == 0 {
			continue
		}
		go func(req rpcRequest) {
			result := any(nil)
			var rpcErr any
			switch req.Method {
			case "initialize":
				result = map[string]any{
					"protocolVersion": "2025-06-18",
					"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}},
					"serverInfo":      map[string]any{"name": server, "version": "1"},
				}
			case "tools/list":
				toolsMu.Lock()
				result = map[string]any{"tools": tools}
				if listed != nil {
					// answered before the calls waiting on it go on
					defer close(listed)
					listed = nil
				}
				toolsMu.Unlock()
			case "tools/call":
				var p struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
					Meta      map[string]any  `json:"_meta"`
				}
				if err := json.Unmarshal(req.Params, &p); err != nil {
					rpcErr = map[string]any{"code": -32602, "message": err.Error()}
					break
				}
				// Claude Code names the call it is making; an agent that does
				// not (Cursor) gets an id of the helper's own.
				id, _ := p.Meta["claudecode/toolUseId"].(string)
				if id == "" {
					id = newCallID()
				}
				payload, _ := json.Marshal(callbackRequest{ToolCallID: id, Name: p.Name, Arguments: p.Arguments})
				httpReq, _ := http.NewRequest(http.MethodPost, callbackURL, bytes.NewReader(payload))
				httpReq.Header.Set("Content-Type", "application/json")
				res, err := client.Do(httpReq)
				if err != nil {
					// The agent hands an MCP error to its model as the
					// call's result, and the model's vendor reads it. A
					// url.Error names the callback URL, its run's token
					// and the gateway's path among them, so the model is
					// told a fixed sentence and the error stays on this
					// computer, in the helper's stderr.
					fmt.Fprintf(os.Stderr, "tool callback: %v\n", err)
					rpcErr = map[string]any{"code": -32000, "message": undelivered(err)}
					break
				}
				body, _ := io.ReadAll(io.LimitReader(res.Body, 32<<20))
				res.Body.Close()
				if res.StatusCode != http.StatusOK {
					// a refusal on the way (the gateway's guard) names the
					// gateway and its address; it is logged, not told
					fmt.Fprintf(os.Stderr, "tool callback: HTTP %d: %s\n", res.StatusCode, clip(body))
					rpcErr = map[string]any{"code": -32000, "message": refused(res.StatusCode)}
					break
				}
				var cb callbackResponse
				if err := json.Unmarshal(body, &cb); err != nil {
					// answered, so the client may have run it
					fmt.Fprintf(os.Stderr, "tool callback: unreadable answer: %v\n", err)
					rpcErr = map[string]any{"code": -32000, "message": callUnknown}
					break
				}
				if len(cb.Tools) > 0 {
					// Claude Code takes up the tools before the result: its
					// next request offers them
					retool(cb.Tools)
				}
				result = map[string]any{"content": cb.Content, "isError": cb.IsError}
			default:
				rpcErr = map[string]any{"code": -32601, "message": "method not found"}
			}
			response := map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(req.ID)}
			if rpcErr != nil {
				response["error"] = rpcErr
			} else {
				response["result"] = result
			}
			respond(response)
			if req.Method == "tools/list" {
				// after the answer: Claude Code has the tools as the
				// interactive mode's first message is sent
				listedFile()
			}
		}(req)
	}
	return in.Err()
}

func newCallID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "call_" + hex.EncodeToString(b[:])
}
