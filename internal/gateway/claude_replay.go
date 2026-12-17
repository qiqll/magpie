package gateway

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/bridgesid"
)

// replaySession is a saved session written for a conversation no run has
// that Claude Code's interactive mode will go on with: Claude Code's own
// transcript of the conversation as far as its last reply, which a run
// started with --resume on it loads, so that only the turn after the reply
// is typed. Told whole, the conversation was the run's first message,
// pasted: a run lost to an update told 229 messages and 3 images that way
// was refused, and every try of it rested an account (#4778), and 25
// images of earlier turns were pasted one by one until the paste timed
// out (#4780). In the transcript, images are image blocks, as Claude Code
// keeps a pasted one.
//
// When the last reply calls tools and their results came back, the
// session is the lines a run started for that turn would have written
// (replayCalls): its first message, then each reply's calls and the
// results that answer them, by their ids. Before, such a conversation had
// no reply to end a transcript on and was told whole in one message (51
// messages, T-361).
//
// Otherwise the session is two lines, the ones a run started at the
// reply's turn would have written: the user's, the conversation before
// the reply as renderClaudePrompt tells it, every turn of it as history
// (none marked as the one to answer: that is the turn typed after the
// reply; the caller's instructions not in it when the run has them after
// Claude Code's system prompt, req.appendPrompt), and the assistant's, the
// reply's words. nil when there is no such reply (none that calls no tool,
// or one with no words), or the file can't be written; the run is then
// told the conversation whole.
func replaySession(dirs []string, work, model string, req *Request) *savedSession {
	if len(dirs) == 0 {
		return nil
	}
	t := &transcript{sid: bridgesid.New(), work: work, model: model, at: time.Now().UTC()}
	split, ok := replayCalls(t, req)
	if !ok {
		t = &transcript{sid: t.sid, work: work, model: model, at: t.at}
		if split, ok = replayReply(t, req); !ok {
			return nil
		}
	}
	// where Claude Code looks: its working folder is the work folder with
	// every link followed (/var is /private/var on a Mac)
	dir := dirs[len(dirs)-1]
	if err := sessionWrite(filepath.Join(dir, t.sid+".jsonl"), t.b); err != nil { // flyingfish: claudectr
		log.Printf("claude: a conversation's transcript couldn't be written (%v); a new Claude Code is told it whole", err)
		return nil
	}
	log.Printf("claude: a new Claude Code goes on with the conversation from a transcript of it (%d messages in %d lines, %d images), typed the last turn's %d", split, t.n, countImages(req.Messages[:split]), len(req.Messages)-split)
	// T-374: the ids a transcript was written with, for a resume later
	// found to fail or hang: what the client sent and what the transcript
	// was given instead (the client's own stays as it sent it)
	if len(t.rewrote) > 0 {
		was := make([]string, 0, len(t.rewrote))
		for id := range t.rewrote {
			was = append(was, id)
		}
		slices.Sort(was)
		shown := was
		if len(shown) > 4 {
			shown = shown[:4]
		}
		pairs := make([]string, 0, len(shown))
		for _, id := range shown {
			pairs = append(pairs, fmt.Sprintf("%q -> %q", id, t.rewrote[id]))
		}
		more := ""
		if len(was) > len(shown) {
			more = fmt.Sprintf(" (and %d more)", len(was)-len(shown))
		}
		what := "ids"
		if len(t.rewrote) == 1 {
			what = "id"
		}
		log.Printf("claude: the transcript rewrote %d call %s the API wouldn't take, as Anthropic's: %s%s", len(t.rewrote), what, strings.Join(pairs, ", "), more)
	}
	// its first message has no marks: the run keeps its cache as the user
	// picked (runTTLFor). With nothing after the last tool results, the run
	// is typed what renderClaudeTurn says for no messages (closeBlocks)
	return &savedSession{session: t.sid, sessions: dirs, since: req.Messages[split:], tui: true, appended: req.appendPrompt, cachePrefix: cachePrefix{ttl: runTTLFor(req, os.Environ())}}
}

// replayReply writes the two lines of a conversation whose last reply
// calls no tool, and says where the turn typed after it begins.
func replayReply(t *transcript, req *Request) (int, bool) {
	split := historyEnd(req.Messages)
	if split < 2 {
		return 0, false
	}
	reply := replyWords(req.Messages[split-1])
	if reply == "" {
		return 0, false
	}
	before := *req
	before.Messages = req.Messages[:split-1]
	// every turn before the reply is history, the last of them the one the
	// reply answers: none is the turn to answer, which is typed after it.
	// Rendered as a first message (renderClaudePrompt's own split), the
	// turn the reply answers was marked <current_turn>, "the turn to answer
	// now", and the resumed run answered it again, or said its tool calls
	// had no results (愛睏柴犬阿茶 on Discord)
	blocks, ok := firstLine(&before, len(before.Messages))
	if !ok {
		return 0, false
	}
	if t.add("user", map[string]any{"role": "user", "content": blocks}) != nil ||
		t.add("assistant", t.reply([]map[string]any{{"type": "text", "text": reply}}, "end_turn")) != nil {
		return 0, false
	}
	return split, true
}

// replayCalls writes the lines of a conversation whose last reply calls
// tools that were answered: the first message of the turn those calls
// are in, as a run started for it was told it (renderClaudePromptAt at the
// turn, history before it), then every reply of the turn, its words and
// its calls (tool_use, under the name the run calls the tool by,
// bridgeName), each followed by the user's line of their results
// (tool_result, by the call's id as Anthropic makes one, replayCallID, a
// tool's images as image blocks). What comes after the last results is
// the turn typed. Claude Code resumes it
// as a turn whose tools have run: a real 2.1.291's interactive mode,
// resumed on five such lines and typed "[continue]", showed both calls
// done and answered from their results, calling nothing again. false,
// and nothing written, when the turn isn't one Anthropic would take as
// such: a call with no result in the message after it, a result of no
// call before it, a call with no id or an id twice, or a call of a tool
// the caller doesn't offer.
func replayCalls(t *transcript, req *Request) (int, bool) {
	msgs := req.Messages
	reply := -1 // the last reply
	for j := len(msgs) - 1; j >= 0; j-- {
		if msgs[j].Role == "assistant" {
			reply = j
			break
		}
	}
	if reply < 0 || !callsTool(msgs[reply]) {
		return 0, false
	}
	last := -1 // the message of the last results
	for j := len(msgs) - 1; j > reply; j-- {
		if hasResults(msgs[j]) {
			last = j
			break
		}
	}
	if last < 0 {
		return 0, false
	}
	// the turn's first call: every reply after the last that calls no
	// tool calls one
	first := historyEnd(msgs)
	for first < len(msgs) && msgs[first].Role != "assistant" {
		first++
	}
	if first < 1 || first > reply || msgs[first-1].Role != "user" {
		return 0, false
	}
	offered := offeredTools(req.Tools)
	var seen []string // the turn's call ids: Anthropic takes each once
	for i := first; i <= last; i++ {
		m := msgs[i]
		if m.Role == "user" {
			if hasResults(m) && msgs[i-1].Role != "assistant" {
				return 0, false
			}
			continue
		}
		if m.Role != "assistant" || i+1 > last || msgs[i+1].Role != "user" {
			return 0, false
		}
		// answered by the ids the client sent, each once as written
		// (replayCallID)
		var calls, results []string
		for _, p := range m.Parts {
			if p.Kind == ToolCall {
				id := t.callID(p.ID)
				if id == "" || !offered[p.Name] || !argsObject(p) || slices.Contains(seen, id) {
					return 0, false
				}
				calls, seen = append(calls, p.ID), append(seen, id)
			}
		}
		for _, p := range msgs[i+1].Parts {
			if p.Kind == ToolResult {
				results = append(results, p.CallID)
			}
		}
		slices.Sort(calls)
		slices.Sort(results)
		if len(calls) == 0 || !slices.Equal(calls, results) {
			return 0, false
		}
	}
	before := *req
	before.Messages = msgs[:first]
	blocks, ok := firstLine(&before, historyEnd(before.Messages))
	if !ok {
		return 0, false
	}
	if t.add("user", map[string]any{"role": "user", "content": blocks}) != nil {
		return 0, false
	}
	for _, m := range msgs[first : last+1] {
		var line map[string]any
		if m.Role == "assistant" {
			line = t.reply(t.callBlocks(m), "tool_use")
		} else if content := t.resultBlocks(m); len(content) > 0 {
			line = map[string]any{"role": "user", "content": content}
		} else {
			// a user message of nothing Claude Code would send
			return 0, false
		}
		if t.add(m.Role, line) != nil {
			return 0, false
		}
	}
	return last + 1, true
}

// firstLine is the content of a transcript's first user line: req told as
// a run's first message is, the turn to answer from split, with no cache
// marks (Claude Code puts its own on what it sends).
func firstLine(req *Request, split int) ([]map[string]any, bool) {
	req.clientCache = nil
	blocks, err := renderClaudePromptAt(req, split)
	if err != nil {
		return nil, false
	}
	for _, b := range blocks {
		delete(b, "cache_control")
	}
	return blocks, true
}

// callBlocks is a reply as Claude Code writes one that calls tools: its
// words, then its calls, each of a tool the caller offers (replayCalls
// checked) under the name the run has it by. Its thinking is left out, as
// a two-line transcript's reply leaves it (replyWords): a signature is the
// turn's own. With thinking on, a real 2.1.291 resumed such a turn and
// thought for its answer, refused nothing.
func (t *transcript) callBlocks(m Message) []map[string]any {
	var blocks []map[string]any
	for _, p := range m.Parts {
		switch {
		case p.Kind == Text && strings.TrimSpace(p.Text) != "":
			blocks = append(blocks, map[string]any{"type": "text", "text": p.Text})
		case p.Kind == ToolCall:
			blocks = append(blocks, map[string]any{"type": "tool_use", "id": t.callID(p.ID), "name": bridgeName(p.Name), "input": argsOf(p)})
		}
	}
	return blocks
}

// resultBlocks is a user message of tool results as Claude Code writes
// one: the results first, each with its text and the tool's images, then
// whatever else the user sent with them.
func (t *transcript) resultBlocks(m Message) []map[string]any {
	var blocks, rest []map[string]any
	for _, p := range m.Parts {
		switch p.Kind {
		case ToolResult:
			var content any = p.Text
			if len(p.Images) > 0 {
				var inner []map[string]any
				if strings.TrimSpace(p.Text) != "" {
					inner = append(inner, map[string]any{"type": "text", "text": p.Text})
				}
				for _, im := range p.Images {
					inner = imageBlocks(inner, &strings.Builder{}, im)
				}
				if len(inner) > 0 {
					content = inner
				}
			}
			b := map[string]any{"type": "tool_result", "tool_use_id": t.callID(p.CallID), "content": content}
			if p.IsError {
				b["is_error"] = true
			}
			blocks = append(blocks, b)
		case Text:
			if strings.TrimSpace(p.Text) != "" {
				rest = append(rest, map[string]any{"type": "text", "text": p.Text})
			}
		case File:
			rest = append(rest, map[string]any{"type": "text", "text": attachmentText(p)})
		case Image:
			rest = imageBlocks(rest, &strings.Builder{}, p)
		}
	}
	return append(blocks, rest...)
}

// hasResults says m holds a tool's results.
func hasResults(m Message) bool {
	return slices.ContainsFunc(m.Parts, func(p Part) bool { return p.Kind == ToolResult })
}

// argsObject says a call's arguments are a JSON object, the only input a
// tool_use takes.
func argsObject(p Part) bool {
	var v map[string]json.RawMessage
	return json.Unmarshal(argsOf(p), &v) == nil && v != nil
}

// replayCallID is a call's id as a transcript has it: one of Anthropic's
// own (toolu_, of [A-Za-z0-9_-], 256 at most) as it is, any other ("call_…" of an
// OpenAI client, "functions.read:0" of Kimi's, one with no prefix) a
// toolu_01 and 22 letters and digits made from it, the shape Anthropic
// gives a call. A conversation of another client's calls went the
// two-line way, or was told whole, and one of OpenAI's ids in Claude
// Code's resumed turn is no id Claude Code ever sends (T-374). It is
// made from the id alone, so each request of a conversation writes it
// the same, a call and its result alike. The client never gets it back:
// the replayed turn is history, and the run's own calls have Anthropic's
// ids, which the client is shown as they are. "" for no id.
func replayCallID(id string) string {
	if id == "" {
		return ""
	}
	if strings.HasPrefix(id, "toolu_") && safeIDChars.MatchString(id) && len(id) <= 256 {
		return id
	}
	// the digest as one number in base 62: a byte each % 62 gave 0 to 7
	// a quarter more often than the rest
	const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	sum := sha256.Sum256([]byte(id))
	n, base, d := new(big.Int).SetBytes(sum[:]), big.NewInt(int64(len(digits))), new(big.Int)
	b := []byte("toolu_01")
	for range 22 {
		n.DivMod(n, base, d)
		b = append(b, digits[d.Int64()])
	}
	return string(b)
}

// transcript is a Claude Code session's lines as they are written, each
// the child of the one before.
type transcript struct {
	sid, work, model string
	at               time.Time
	parent           any
	b                []byte
	n                int
	// rewrote is each call id the transcript was given in place of one the
	// API wouldn't take (replayCallID, T-374), the client's → the
	// transcript's
	rewrote map[string]string
}

// callID is replayCallID, and keeps what it changed for the log.
func (t *transcript) callID(id string) string {
	out := replayCallID(id)
	if out != id && id != "" {
		if t.rewrote == nil {
			t.rewrote = map[string]string{}
		}
		t.rewrote[id] = out
	}
	return out
}

func (t *transcript) add(kind string, message map[string]any) error {
	uuid := newUUID()
	b, err := json.Marshal(map[string]any{
		"parentUuid":  t.parent,
		"isSidechain": false,
		"userType":    "external",
		"cwd":         t.work,
		"sessionId":   t.sid,
		"type":        kind,
		"message":     message,
		"uuid":        uuid,
		"timestamp":   t.at.Format("2006-01-02T15:04:05.000Z"),
	})
	if err != nil {
		return err
	}
	t.b = append(append(t.b, b...), '\n')
	t.parent, t.at, t.n = uuid, t.at.Add(time.Millisecond), t.n+1
	return nil
}

// reply is an assistant line's message, of content, that stopped for stop.
func (t *transcript) reply(content []map[string]any, stop string) map[string]any {
	return map[string]any{
		"id":            "msg_" + strings.ReplaceAll(newUUID(), "-", ""),
		"type":          "message",
		"role":          "assistant",
		"model":         t.model,
		"content":       content,
		"stop_reason":   stop,
		"stop_sequence": nil,
		"usage":         map[string]any{"input_tokens": 0, "output_tokens": 0},
	}
}

// replyWords is what a reply says, its thinking left out.
func replyWords(m Message) string {
	var words []string
	for _, p := range m.Parts {
		if p.Kind == Text && strings.TrimSpace(p.Text) != "" {
			words = append(words, p.Text)
		}
	}
	return strings.Join(words, "\n\n")
}
