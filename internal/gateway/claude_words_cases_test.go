package gateway

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

// wordsCases is what the bridge tells a run in each place its own words go
// (claudeWords), named: a first message with the caller's instructions, a
// history with images and calls before and in the turn to answer, a turn
// in a run going on, each environment note, each tool choice, the answer
// ask, the still-running results and the MCP answers a call is given. It
// uses only what the bridge had before T-303, so the same cases render at
// START_SHA (claude_words_default.txt was written there).
func wordsCases(t *testing.T) []string {
	t.Helper()
	img := Part{Kind: Image, MediaType: "image/png", Data: "iVBORw0KGgo="}
	call := Part{Kind: ToolCall, ID: "c1", Name: "read", Args: json.RawMessage(`{}`)}
	result := Part{Kind: ToolResult, CallID: "c1", Text: "ok"}
	text := func(s string) Part { return Part{Kind: Text, Text: s} }
	tools := []Tool{{Name: "read", Schema: json.RawMessage(`{"type":"object"}`)}}
	conversations := map[string][]Message{
		"first":          {{Role: "user", Parts: []Part{text("hi")}}},
		"first image":    {{Role: "user", Parts: []Part{text("look"), img}}},
		"history":        {{Role: "user", Parts: []Part{text("a")}}, {Role: "assistant", Parts: []Part{text("b")}}, {Role: "user", Parts: []Part{text("c")}}},
		"earlier images": {{Role: "user", Parts: []Part{text("a"), img}}, {Role: "assistant", Parts: []Part{text("b")}}, {Role: "user", Parts: []Part{text("c")}}},
		"both images":    {{Role: "user", Parts: []Part{text("a"), img}}, {Role: "assistant", Parts: []Part{text("b")}}, {Role: "user", Parts: []Part{text("c"), img}}},
		"calls":          {{Role: "user", Parts: []Part{text("a")}}, {Role: "assistant", Parts: []Part{text("b")}}, {Role: "user", Parts: []Part{text("c")}}, {Role: "assistant", Parts: []Part{call}}, {Role: "user", Parts: []Part{result, img}}},
	}
	var out []string
	add := func(name, s string) { out = append(out, "## "+name+"\n"+s) }
	flat := func(blocks []map[string]any) string {
		var b strings.Builder
		for _, x := range blocks {
			if x["type"] == "image" {
				b.WriteString("<IMG>")
				continue
			}
			s, _ := x["text"].(string)
			b.WriteString(s)
		}
		return b.String()
	}
	for _, name := range []string{"first", "first image", "history", "earlier images", "both images", "calls"} {
		for _, sys := range []string{"", "be brief"} {
			req := &Request{System: sys, Messages: conversations[name], Tools: tools}
			blocks, err := renderClaudePrompt(req)
			if err != nil {
				t.Fatal(err)
			}
			add(fmt.Sprintf("prompt %s, system %q", name, sys), flat(blocks))
		}
		blocks, err := renderClaudePromptAt(&Request{Messages: conversations[name], Tools: tools}, len(conversations[name]))
		if err != nil {
			t.Fatal(err)
		}
		add("whole "+name, flat(blocks))
		add("turn "+name, flat(renderClaudeTurn(conversations[name], tools)))
	}
	envs := map[string]*Request{
		"elsewhere":      {envElsewhere: true},
		"elsewhere lean": {envElsewhere: true, leanPrompt: true},
		"turns":          {envElsewhere: true, envInTurns: true, envDir: "/home/u/proj"},
		"unknown":        {envUnknown: true},
		"required":       {ToolChoice: "required"},
		"named":          {ToolChoice: "name:read"},
	}
	for _, name := range []string{"elsewhere", "elsewhere lean", "turns", "unknown", "required", "named"} {
		req := envs[name]
		req.System = "be brief"
		req.Messages = conversations["first"]
		req.Tools = tools
		blocks, err := renderClaudePrompt(req)
		if err != nil {
			t.Fatal(err)
		}
		add("instructions "+name, flat(blocks))
		add("lean "+name, leanSystem(req))
	}
	add("answer ask", answerAsk(answerToolName))
	for _, name := range []string{"", "read"} {
		b, _ := json.Marshal(stillRunning(`toolu_"1"`, name))
		add(fmt.Sprintf("still running %q", name), string(b))
	}
	add("text calls ask", textCallsAsk)
	// the MCP answers: a call of a tool the turn can't use, and the answer
	// tool's call that fits
	s, err := compileAnswerSchema(json.RawMessage(`{"type":"object"}`))
	if err != nil {
		t.Fatal(err)
	}
	run := &subscriptionRun{pending: map[string]chan mcpToolResult{}, allowed: map[string]bool{}, answerName: answerToolName, answerSchema: s}
	b := &subscriptionBridge{runs: map[string]*subscriptionRun{"run": run}, calls: map[string]*subscriptionRun{}}
	for _, name := range []string{"read", answerToolName} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{"tool_call_id":"toolu_1","name":"`+name+`","arguments":{}}`))
		r.SetPathValue("token", "run")
		rec := httptest.NewRecorder()
		b.mcpCall(rec, r)
		add("mcp "+name, rec.Body.String())
	}
	return out
}
