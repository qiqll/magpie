package gateway

import (
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/provider"
)

// A Codex turn holding no agent message, as written or escaped, is told
// so off a look through its bytes, without walking its input's items.
func TestCodexMainHasSealedAgentMessageWalksNoItem(t *testing.T) {
	body := largeConversation(provider.Responses, "m", 75_000)
	if mayBeAgentMessage(body) {
		t.Skip("the fixture has an ASCII escape")
	}
	walked := 0
	was := sealedWalk
	sealedWalk = func(body []byte, f func([]byte) bool) bool { walked++; return was(body, f) }
	defer func() { sealedWalk = was }()
	if hasSealedAgentMessage(body) || walked != 0 {
		t.Fatalf("walked the input %d times for a turn with no agent message", walked)
	}
	sealed := strings.Replace(string(body), `"input":[`, `"input":[{"type":"agent_message","content":[{"type":"encrypted_content","encrypted_content":"gAAAAABoXyZ_abc"}]},`, 1)
	if !hasSealedAgentMessage([]byte(sealed)) || walked != 1 {
		t.Fatalf("a sealed agent message: walked %d", walked)
	}
}

// An agent message written as \u escapes is still found: the fast look
// can't rule one out when the body carries an escape that may write a
// printable ASCII letter.
func TestCodexMainHasSealedAgentMessageEscaped(t *testing.T) {
	item := `{"type":"agent_message","content":[{"type":"encrypted_content","encrypted_content":"gAAAAABoXyZ_abc"}]}`
	escaped := strings.Replace(item, "agent_message", "agent_mess\\u0061ge", 1)
	if !mayBeAgentMessage([]byte(escaped)) {
		t.Fatal("an escaped agent_message was ruled out")
	}
	if !hasSealedAgentMessage([]byte(`{"input":[` + escaped + `]}`)) {
		t.Error("an escaped sealed agent message was not found")
	}
	if hasSealedAgentMessage([]byte(`{"input":[`+item+`]}`)) != true {
		t.Error("a sealed agent message was not found")
	}
	if hasSealedAgentMessage([]byte(`{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"agent_message"}]}]}`)) {
		t.Error("a plain user message was taken as a sealed agent message")
	}
}
