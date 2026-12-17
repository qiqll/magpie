package gateway

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// A conversation whose last reply calls tools, answered, goes on in a
// transcript of Claude Code's own lines: the turn's first message, each
// reply's calls and the results that answer them by id, a tool's images
// as image blocks. Only what came after the last results is typed, and
// with nothing after them the run is typed renderClaudeTurn's word for no
// messages. Before, such a conversation had no reply that calls no tool,
// replaySession gave nil, and its 51 messages were told as one first
// message (T-361).
func TestClaudeTUIReplayGoesOnFromToolResults(t *testing.T) {
	img := base64.StdEncoding.EncodeToString(pngBytes)
	user := func(s string) Message { return Message{Role: "user", Parts: []Part{{Kind: Text, Text: s}}} }
	reply := func(s string) Message { return Message{Role: "assistant", Parts: []Part{{Kind: Text, Text: s}}} }
	call := func(words string, ids ...string) Message {
		m := Message{Role: "assistant", Parts: []Part{{Kind: Thinking, Text: "T thought", Signature: "sig"}}}
		if words != "" {
			m.Parts = append(m.Parts, Part{Kind: Text, Text: words})
		}
		for _, id := range ids {
			m.Parts = append(m.Parts, Part{Kind: ToolCall, ID: id, Name: "read", Args: json.RawMessage(`{"path":"` + id + `.txt"}`)})
		}
		return m
	}
	result := func(id, s string) Part { return Part{Kind: ToolResult, CallID: id, Text: s} }
	results := func(ps ...Part) Message { return Message{Role: "user", Parts: ps} }
	withImage := result("c1", "R1 result")
	withImage.Images = []Part{{Kind: Image, MediaType: "image/png", Data: img}}
	firstAsk := Message{Role: "user", Parts: []Part{{Kind: Image, MediaType: "image/png", Data: img}, {Kind: Text, Text: "U0 first ask"}}}

	type wantLine struct {
		kind string
		has  []string // in the line's content
	}
	for _, tc := range []struct {
		name  string
		msgs  []Message
		lines []wantLine
		typed int
	}{
		{"a first turn of calls", []Message{
			firstAsk, call("C1 words", "c1"), results(withImage),
			call("", "c2a", "c2b"), results(result("c2b", "R2b result"), result("c2a", "R2a result"))},
			[]wantLine{
				{"user", []string{"U0 first ask", `"data":"` + img + `"`}},
				{"assistant", []string{`"text":"C1 words"`, `"id":"` + replayCallID("c1") + `"`, `"name":"` + bridgeName("read") + `"`, `"input":{"path":"c1.txt"}`}},
				{"user", []string{`"tool_use_id":"` + replayCallID("c1") + `"`, `"text":"R1 result"`, `"data":"` + img + `"`}},
				{"assistant", []string{`"id":"` + replayCallID("c2a") + `"`, `"id":"` + replayCallID("c2b") + `"`}},
				{"user", []string{`"tool_use_id":"` + replayCallID("c2b") + `"`, `"content":"R2b result"`, `"tool_use_id":"` + replayCallID("c2a") + `"`}},
			}, 0},
		{"calls after a reply", []Message{
			user("U0 first ask"), reply("A0 answer"), user("U1 second ask"), call("", "c1"), results(result("c1", "R1 result"))},
			[]wantLine{
				{"user", []string{"U0 first ask", "A0 answer", "U1 second ask", "conversation_history", "current_turn"}},
				{"assistant", []string{`"id":"` + replayCallID("c1") + `"`}},
				{"user", []string{`"tool_use_id":"` + replayCallID("c1") + `"`, "R1 result"}},
			}, 0},
		{"the user's words after the results", []Message{
			user("U0 first ask"), call("", "c1"), results(result("c1", "R1 result"), Part{Kind: Text, Text: "W words with them"}), user("U2 newest ask")},
			[]wantLine{
				{"user", []string{"U0 first ask"}},
				{"assistant", []string{`"id":"` + replayCallID("c1") + `"`}},
				{"user", []string{`"tool_use_id":"` + replayCallID("c1") + `"`, "W words with them"}},
			}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			req := &Request{System: "rules", Tools: []Tool{{Name: "read"}}, Messages: tc.msgs}
			s := replaySession([]string{dir}, dir, "claude-sonnet-5", req)
			if s == nil {
				t.Fatal("no transcript: the conversation is told whole")
			}
			b, err := os.ReadFile(filepath.Join(dir, s.session+".jsonl"))
			s.discard()
			if err != nil {
				t.Fatal(err)
			}
			if len(s.since) != tc.typed {
				t.Fatalf("typed %d messages, want %d", len(s.since), tc.typed)
			}
			if tc.typed == 0 {
				typed, _ := json.Marshal(renderClaudeTurn(req.Messages[len(req.Messages)-len(s.since):], req.Tools))
				if string(typed) != `[{"text":"[continue]","type":"text"}]` {
					t.Fatalf("typed %s", typed)
				}
			} else if got := s.since[0].Parts[0].Text; got != "U2 newest ask" {
				t.Fatalf("typed %q first", got)
			}
			raw := strings.Split(strings.TrimSpace(string(b)), "\n")
			if len(raw) != len(tc.lines) {
				t.Fatalf("%d lines, want %d:\n%s", len(raw), len(tc.lines), b)
			}
			parent := ""
			for i, l := range raw {
				var line struct {
					Type       string  `json:"type"`
					UUID       string  `json:"uuid"`
					ParentUUID *string `json:"parentUuid"`
					SessionID  string  `json:"sessionId"`
					Message    struct {
						Role    string            `json:"role"`
						Content []json.RawMessage `json:"content"`
						Stop    string            `json:"stop_reason"`
					} `json:"message"`
				}
				if err := json.Unmarshal([]byte(l), &line); err != nil {
					t.Fatalf("line %d: %v", i+1, err)
				}
				if line.Type != tc.lines[i].kind || line.Message.Role != tc.lines[i].kind || line.SessionID != s.session {
					t.Fatalf("line %d is a %s line, want %s: %s", i+1, line.Type, tc.lines[i].kind, l)
				}
				if (i == 0) != (line.ParentUUID == nil) || i > 0 && *line.ParentUUID != parent {
					t.Fatalf("line %d isn't the child of the line before: %s", i+1, l)
				}
				parent = line.UUID
				content, _ := json.Marshal(line.Message.Content)
				for _, w := range tc.lines[i].has {
					if !strings.Contains(string(content), w) {
						t.Fatalf("line %d doesn't have %s: %s", i+1, w, content)
					}
				}
				if strings.Contains(string(content), "cache_control") || strings.Contains(string(content), "T thought") || strings.Contains(string(content), `"sig"`) {
					t.Fatalf("line %d has a cache mark or the reply's thinking: %s", i+1, content)
				}
				if line.Type == "assistant" && line.Message.Stop != "tool_use" {
					t.Fatalf("line %d stopped for %q", i+1, line.Message.Stop)
				}
				if i > 0 && line.Type == "user" {
					var first struct {
						Type string `json:"type"`
					}
					json.Unmarshal(line.Message.Content[0], &first)
					if first.Type != "tool_result" {
						t.Fatalf("line %d doesn't open with its results: %s", i+1, content)
					}
				}
			}
			// the first line is the turn's first message as a run started
			// for it was told: with replies before, the ask is the turn to
			// answer and the replies are history
			if tc.name == "calls after a reply" && !strings.Contains(raw[0], "U1 second ask") {
				t.Fatalf("the first line: %s", raw[0])
			}
		})
	}
}

// A conversation whose calls aren't a turn Anthropic would take as one —
// a call with no result after it, a result of another call, a call of a
// tool the caller doesn't offer, a call with no id — is told as
// before: in a two-line transcript after the last reply that calls no
// tool, or whole when there is none.
func TestClaudeTUIReplayCallsOnlyWhenAnswered(t *testing.T) {
	user := func(s string) Message { return Message{Role: "user", Parts: []Part{{Kind: Text, Text: s}}} }
	call := func(id, name string) Message {
		return Message{Role: "assistant", Parts: []Part{{Kind: ToolCall, ID: id, Name: name, Args: json.RawMessage(`{}`)}}}
	}
	result := func(id string) Message {
		return Message{Role: "user", Parts: []Part{{Kind: ToolResult, CallID: id, Text: "R result"}}}
	}
	for _, tc := range []struct {
		name string
		msgs []Message
	}{
		{"ends on a call", []Message{user("U0"), call("c1", "read")}},
		{"another call's result", []Message{user("U0"), call("c1", "read"), result("c9")}},
		{"one of two calls answered", []Message{user("U0"), {Role: "assistant", Parts: []Part{
			{Kind: ToolCall, ID: "c1", Name: "read"}, {Kind: ToolCall, ID: "c2", Name: "read"}}}, result("c1")}},
		{"a result after words", []Message{user("U0"), call("c1", "read"), user("U1"), result("c1")}},
		{"a tool not offered", []Message{user("U0"), call("c1", "write"), result("c1")}},
		{"a call with no id", []Message{user("U0"), call("", "read"), result("")}},
		{"one id twice in the turn", []Message{user("U0"), call("c1", "read"), result("c1"), call("c1", "read"), result("c1")}},
		{"arguments that aren't an object", []Message{user("U0"), {Role: "assistant", Parts: []Part{
			{Kind: ToolCall, ID: "c1", Name: "read", Args: json.RawMessage(`[1]`)}}}, result("c1")}},
		{"an empty message among the results", []Message{user("U0"), call("c1", "read"), result("c1"), user(" "),
			call("c2", "read"), result("c2")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			req := &Request{Tools: []Tool{{Name: "read"}}, Messages: tc.msgs}
			if s := replaySession([]string{dir}, dir, "claude-sonnet-5", req); s != nil {
				b, _ := os.ReadFile(filepath.Join(dir, s.session+".jsonl"))
				s.discard()
				t.Fatalf("a transcript was written:\n%s", b)
			}
			if left, _ := os.ReadDir(dir); len(left) != 0 {
				t.Fatalf("%d files left", len(left))
			}
		})
	}
	// with a reply that calls no tool before them, the two lines as before
	dir := t.TempDir()
	req := &Request{Tools: []Tool{{Name: "read"}}, Messages: []Message{
		user("U0"), {Role: "assistant", Parts: []Part{{Kind: Text, Text: "A0 answer"}}}, user("U1"), call("c1", "write"), result("c1")}}
	s := replaySession([]string{dir}, dir, "claude-sonnet-5", req)
	if s == nil {
		t.Fatal("no transcript")
	}
	b, _ := os.ReadFile(filepath.Join(dir, s.session+".jsonl"))
	s.discard()
	if n := strings.Count(strings.TrimSpace(string(b)), "\n") + 1; n != 2 || len(s.since) != 3 {
		t.Fatalf("%d lines, typed %d:\n%s", n, len(s.since), b)
	}
}

// A turn of another client's calls ("call_…" of an OpenAI client,
// "functions.read:0" of Kimi's, "fc_…|…") goes on from a transcript too,
// each id written as one of Anthropic's own (toolu_01 and 22 letters and
// digits), a call and its result alike, the same for each request of the
// conversation; an id of Anthropic's is kept. The client's messages keep
// their ids. Before, an id outside [A-Za-z0-9_-] was told whole, and an
// OpenAI one went into Claude Code's turn as no id it sends (T-374).
func TestClaudeTUIReplayForeignCallIDs(t *testing.T) {
	ids := []string{"call_abc123", "functions.read:0", "fc_68a|item 1", "toolu_bad id", "toolu_" + strings.Repeat("x", 251), "toolu_01AbcDEF"}
	msgs := []Message{{Role: "user", Parts: []Part{{Kind: Text, Text: "U0"}}}}
	for _, id := range ids {
		msgs = append(msgs,
			Message{Role: "assistant", Parts: []Part{{Kind: ToolCall, ID: id, Name: "read", Args: json.RawMessage(`{}`)}}},
			Message{Role: "user", Parts: []Part{{Kind: ToolResult, CallID: id, Text: "R " + id}}})
	}
	shaped := regexp.MustCompile(`^toolu_01[0-9A-Za-z]{22}$`)
	write := func() []string {
		dir := t.TempDir()
		req := &Request{Tools: []Tool{{Name: "read"}}, Messages: msgs}
		s := replaySession([]string{dir}, dir, "claude-sonnet-5", req)
		if s == nil {
			t.Fatal("no transcript: the conversation is told whole")
		}
		b, err := os.ReadFile(filepath.Join(dir, s.session+".jsonl"))
		s.discard()
		if err != nil {
			t.Fatal(err)
		}
		raw := strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(raw) != 1+2*len(ids) {
			t.Fatalf("%d lines:\n%s", len(raw), b)
		}
		var got []string
		for i, id := range ids {
			var call, result struct {
				Message struct {
					Content []struct {
						ID        string `json:"id"`
						ToolUseID string `json:"tool_use_id"`
						Content   string `json:"content"`
					} `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal([]byte(raw[1+2*i]), &call) != nil || json.Unmarshal([]byte(raw[2+2*i]), &result) != nil ||
				len(call.Message.Content) == 0 || len(result.Message.Content) == 0 {
				t.Fatalf("%s's lines:\n%s\n%s", id, raw[1+2*i], raw[2+2*i])
			}
			c, r := call.Message.Content[0], result.Message.Content[0]
			switch {
			case id == "toolu_01AbcDEF" && c.ID != id:
				t.Fatalf("Anthropic's id %s written as %s", id, c.ID)
			case id != "toolu_01AbcDEF" && !shaped.MatchString(c.ID):
				t.Fatalf("%s written as %s, not one of Anthropic's", id, c.ID)
			case r.ToolUseID != c.ID || r.Content != "R "+id:
				t.Fatalf("%s's result answers %s (%q), its call is %s", id, r.ToolUseID, r.Content, c.ID)
			}
			got = append(got, c.ID)
		}
		for _, id := range ids[:len(ids)-1] {
			if strings.Contains(string(b), `"`+id+`"`) {
				t.Fatalf("the transcript has the client's id %s:\n%s", id, b)
			}
		}
		for i, m := range req.Messages[1:] {
			if p := m.Parts[0]; p.ID+p.CallID != ids[i/2] {
				t.Fatalf("the client's message %d now has %q", i+1, p.ID+p.CallID)
			}
		}
		return got
	}
	first, again := write(), write()
	if !slices.Equal(first, again) {
		t.Fatalf("written %v, then %v", first, again)
	}
	slices.Sort(first)
	if len(slices.Compact(first)) != len(ids) {
		t.Fatalf("ids written alike: %v", again)
	}

	// a client's id whose toolu_ is another call's of the turn is one id
	// twice, and a result of the toolu_ made for a call's id answers no
	// call the client made: the turn goes the old way
	twin := replayCallID("call_x")
	call := func(id string) Part { return Part{Kind: ToolCall, ID: id, Name: "read", Args: json.RawMessage(`{}`)} }
	result := func(id string) Part { return Part{Kind: ToolResult, CallID: id, Text: "R"} }
	for name, turn := range map[string][]Message{
		"one id twice":            {{Role: "assistant", Parts: []Part{call("call_x"), call(twin)}}, {Role: "user", Parts: []Part{result("call_x"), result(twin)}}},
		"a result of the made id": {{Role: "assistant", Parts: []Part{call("call_x")}}, {Role: "user", Parts: []Part{result(twin)}}},
	} {
		dir := t.TempDir()
		req := &Request{Tools: []Tool{{Name: "read"}}, Messages: append([]Message{{Role: "user", Parts: []Part{{Kind: Text, Text: "U0"}}}}, turn...)}
		if s := replaySession([]string{dir}, dir, "claude-sonnet-5", req); s != nil {
			s.discard()
			t.Fatalf("%s: a transcript was written", name)
		}
	}
}

// T-374: a transcript replay that rewrote a call id the API wouldn't take
// says so in the log, the client's id and the one the transcript was
// given, so a resume later found to fail can be traced from it.
func TestClaudeTUIReplayLogsRewrittenCallIDs(t *testing.T) {
	dir := t.TempDir()
	req := &Request{Tools: []Tool{{Name: "read"}}, Messages: []Message{
		{Role: "user", Parts: []Part{{Kind: Text, Text: "U0"}}},
		{Role: "assistant", Parts: []Part{{Kind: ToolCall, ID: "call_abc123", Name: "read", Args: json.RawMessage(`{}`)}}},
		{Role: "user", Parts: []Part{{Kind: ToolResult, CallID: "call_abc123", Text: "R"}}},
	}}
	var logged bytes.Buffer
	was := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(was) })
	s := replaySession([]string{dir}, dir, "claude-sonnet-5", req)
	if s == nil {
		t.Fatal("no transcript")
	}
	s.discard()
	want := `the transcript rewrote 1 call id the API wouldn't take, as Anthropic's: "call_abc123" -> "` + replayCallID("call_abc123") + `"`
	if !strings.Contains(logged.String(), want) {
		t.Fatalf("log lacks %q:\n%s", want, logged.String())
	}
}
