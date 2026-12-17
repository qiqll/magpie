package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// compressKeepTurns is how many of the conversation's latest turns are
// kept as they were; everything before them is summarized.
const compressKeepTurns = 3

// compressMost is how long the summary may take, and compressTimeout the
// longest one request of it is given.
const (
	compressTimeout = 2 * time.Minute // the longest one try of the summary is given
	compressMost    = 3 * time.Minute // and the whole of it, with the waits before a try
)

// compressSaid opens the compressed session, before the summary: the
// account's run is told what it is going on from, as Claude Code's own
// compaction tells it, without saying whose account saw the conversation
// before (T-380).
const compressSaid = "The earlier part of this conversation is summarized below; the most recent turns follow as they were. Go on from it.\n\n"

// compressApplies says whether a turn is to be compressed: the switch is
// on with a model to ask, the account is a subscription's, the client
// places no cache marks of its own, the turn isn't a subagent's, and the
// conversation already carries the user's threshold (T-359,
// settings.CompressFromTokens: 100K by default, at least which an account
// that has never answered the conversation is given it summarized by an
// API key model into a session of its own rather than told whole — a
// first request carrying a conversation hundreds of messages long is what
// one account passed between people looks like, the thing the owner asked
// to avoid, 2026-12-11). A turn going the -p way is compressed too, told
// the compressed conversation as one message (compressForeign).
func compressApplies(req *Request, p provider.Provider) bool {
	s := settings.Shared()
	if !s.CompressForeign || strings.TrimSpace(s.CompressModel) == "" || p.Account == nil {
		return false
	}
	if req == nil || req.clientCache != nil || req.subagent || req.told {
		return false
	}
	return conversationTokens(req) >= s.CompressFromTokens()
}

// conversationTokens is a token count of the conversation alone (its
// system prompt and messages, not the tools' schemas), on the same
// characters-a-quarter-of-a-token rule as estimate.
func conversationTokens(req *Request) int {
	n := len(req.System)
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			n += len(p.Text) + len(p.Args) + len(p.Name)
		}
	}
	return n / 4
}

// compressForeign is the turn's conversation written as a session this
// account goes on from (--resume), after an API key model summarized what
// came before its last turns (T-358): the summary and the recent turns,
// so neither this account nor its vendor is sent a conversation hundreds
// of messages long that began elsewhere. kept keeps a streaming client
// alive while the summary is asked. An error is the turn's: it is never
// sent whole instead (the owner, 2026-12-11). nil, no error, when nothing
// is to be compressed (compressApplies) or the conversation before the
// kept turns has no words.
func (s *Server) compressForeign(ctx context.Context, req *Request, p provider.Provider, model, configDir string, kept func() func()) (*savedSession, error) {
	if !compressApplies(req, p) {
		return nil, nil
	}
	ref := strings.TrimSpace(settings.Shared().CompressModel)
	if err := provider.CheckAPIModel(ref); err != nil {
		return nil, fmt.Errorf("compression is on, and its model %q is not one magpie may ask (%v): pick another in Settings › Growth policy, or turn compression off", ref, err)
	}
	binary, err := claudeBinaryIn(configDir) // flyingfish: claudectr
	if err != nil {
		return nil, err
	}
	// a turn going the -p way (claudePrintWhy) can't resume a session:
	// its compressed conversation is told as one message below (toldAs)
	print := claudePrintWhy(req, binary) != ""
	// where startRun will put the run and its session, the same folders
	// compactAway looks for its /compact in
	work := ""
	if binary.wsl == nil {
		work = s.subscription.callerWork(req, binary, configDir)
	}
	if work == "" {
		if work, err = claudeWorkDir(); err != nil {
			return nil, err
		}
	}
	dirs := claudeSessions(configDir, binary.inCtr(work)) // flyingfish: claudectr
	if len(dirs) == 0 {
		return nil, nil
	}
	end := userTurnStart(req.Messages, compressKeepTurns)
	if end < 0 {
		// one user turn, the conversation's own request: nothing before
		// it to summarize, and it is never
		return nil, nil
	}
	older, recent := req.Messages[:end], req.Messages[end:]
	text := conversationText(older)
	if strings.TrimSpace(text) == "" {
		// nothing before the kept turns: the last turns are the
		// conversation's own, and go on as they are
		return nil, nil
	}
	// the user's redaction applies here as it does to a request's body:
	// this text goes to a vendor magpie's own ask picked, and a value
	// masked in the conversation isn't sent in its place. The chat path
	// masks it again (redactedHits) unless that provider is set to skip
	// it; this holds then too
	if masked, _, err := maskedText(ctx, text); err != nil {
		return nil, fmt.Errorf("compressing the conversation: masking its values failed (%w); nothing was sent", err)
	} else {
		text = masked
	}
	if room := compressBudget(ref); room <= 0 {
		return nil, fmt.Errorf("compressing the conversation: model %q has too little known context for a safe summary request", ref)
	} else {
		text = cutMiddle(text, room/2, room/2)
	}
	key := compressKey(text, ref)
	said, err := cachedSummary(key)
	if err != nil {
		return nil, err
	}
	if said == "" {
		alive := kept()
		said, err = s.askSummary(ctx, ref, text)
		alive()
		if err != nil {
			return nil, fmt.Errorf("compressing the conversation this account hasn't seen failed: %w; nothing was sent to it", err)
		}
		// the reply comes back unmasked (the chat path's done puts the
		// values back): a value it repeats is masked again, so the
		// account's session never carries it
		if masked, _, maskErr := maskedText(ctx, said); maskErr != nil {
			return nil, fmt.Errorf("compressing the summary: masking its values failed (%w); nothing was sent", maskErr)
		} else {
			said = masked
		}
		keepSummary(key, said)
	}
	// the run is told the summary and then the recent turns, as a
	// conversation that opened with it, and the last reply; the turn after
	// it is typed alone
	opened := *req
	opened.Messages = append([]Message{{Role: "user", Parts: []Part{{Kind: Text, Text: compressSaid + strings.TrimSpace(said)}}}}, recent...)
	opened.clientCache = nil
	if print {
		// a -p turn, or one Claude Code can't run interactively here: it
		// is told the compressed conversation as one message (toldAs),
		// never resumed on a session it wouldn't read
		req.toldAs = opened.Messages
		log.Printf("claude: a conversation of ~%dK tokens %s: %d messages summarized by %s, its last %d kept, told to this account as one message", conversationTokens(req)/1000, compressWhence(ctx, p), len(older), ref, len(recent))
		return nil, nil
	}
	from := replaySession(dirs, binary.inCtr(work), model, &opened) // flyingfish: claudectr
	if from == nil {
		// no session could be written (a call with no result after it,
		// say): the turn is told the compressed conversation as one
		// message (toldAs), which is still not the history it began with,
		// and the conversation's keys stay the client's messages'
		req.toldAs = opened.Messages
		log.Printf("claude: the compressed conversation couldn't be written as a session; the account is told it as one message")
		return nil, nil
	}
	log.Printf("claude: a conversation of ~%dK tokens %s: %d messages summarized by %s, its last %d kept, for this account to go on from", conversationTokens(req)/1000, compressWhence(ctx, p), len(older), ref, len(recent))
	return from, nil
}

// claudeConvKey is the context's claude-affinity key of the turn's
// conversation (claudeAffinityKey), as routing made it.
type claudeConvKey struct{}

// withClaudeConv is ctx carrying conv, the turn's claude-affinity key; ctx
// as it is when there is none.
func withClaudeConv(ctx context.Context, conv string) context.Context {
	if conv == "" {
		return ctx
	}
	return context.WithValue(ctx, claudeConvKey{}, conv)
}

// compressWhence is what a compression's log says of the conversation, by
// claude-affinity's record of the account that answered it last (T-360):
// this account (no run or saved session of it found for this turn: the
// affinity key is not the key a run or session is found by), another
// account, or none known. Before T-370 every one was said to have "began
// elsewhere", the one this account had answered all along too. It only
// words the log: such a conversation is compressed all the same (T-370,
// the conservative choice), since what this account was sent of it before
// may itself have been a summary.
func compressWhence(ctx context.Context, p provider.Provider) string {
	conv, _ := ctx.Value(claudeConvKey{}).(string)
	if conv == "" {
		return "with no record of the account that answered it"
	}
	e, ok := claudeAnswered(conv)
	switch {
	case !ok:
		return "with no record of the account that answered it"
	case p.Account != nil && e.Provider == p.ID && strings.EqualFold(e.Account, p.Account.User):
		return "this account answered before, with no run or saved session of it found for this turn"
	default:
		return "last answered by another account"
	}
}

// userTurnStart is where the turns kept as they were begin in msgs: the
// last keep of the user's turns, or fewer where there are fewer, but at
// least one summarized (-1 when there is nothing before it: a single
// user turn, the conversation's own request, is never summarized).
func userTurnStart(msgs []Message, keep int) int {
	var turns []int
	for i, m := range msgs {
		if userTurn(m) {
			turns = append(turns, i)
		}
	}
	if len(turns) < 2 {
		return -1
	}
	if keep > len(turns)-1 {
		keep = len(turns) - 1
	}
	return turns[len(turns)-keep]
}

// userTurn is a message the user sent, not a tool's answer.
func userTurn(m Message) bool {
	if m.Role != "user" {
		return false
	}
	for _, p := range m.Parts {
		if p.Kind == ToolResult {
			return false
		}
	}
	return true
}

// conversationText is msgs as plain text a model reads, each turn named,
// a tool's call and result kept short: what the compression summarizes.
// A conversation longer than compressInput is cut in the middle, so the
// model is still asked what a small window takes, its opening and its end
// (where the work stands) kept.
func conversationText(msgs []Message) string {
	var b strings.Builder
	for _, m := range msgs {
		switch m.Role {
		case "user", "assistant":
		default:
			continue
		}
		for _, p := range m.Parts {
			switch p.Kind {
			case Text:
				if t := strings.TrimSpace(p.Text); t != "" && userTurn(m) {
					fmt.Fprintf(&b, "User: %s\n\n", t)
				} else if t != "" && m.Role == "assistant" {
					fmt.Fprintf(&b, "Assistant: %s\n\n", t)
				}
			case ToolCall:
				fmt.Fprintf(&b, "Assistant called %s: %s\n", p.Name, cutText(string(p.Args), 2000))
			case ToolResult:
				// a user message that is a tool's answer (userTurn is
				// false for it): what the tool found, which the summary is
				// asked to keep
				fmt.Fprintf(&b, "Tool %s answered: %s\n", p.CallID, cutText(p.Text, 2000))
			}
		}
	}
	return b.String()
}

// compressInput is the most of a conversation the summarizer is sent, in
// runes: a cheap model's window is not the subscription's, and a CJK rune
// is about one token.
const compressInput = 120_000

// compressRoom is what the summarizer's answer and its system prompt are
// left of that window, and the fewest runes a conversation is cut to.
const (
	compressRoom   = 12_000
	compressOutput = 8_192
)

// compressBudget is how much of a conversation the summarizer at ref is
// sent, in runes: its model's window less compressRoom and compressOutput,
// and at most compressInput when the window is larger. ContextOf is the
// vendor's own where it says, else the catalog's; 0 when the window is
// unknown or too small, and the turn is refused.
func compressBudget(ref string) int {
	p, model, ok := provider.Resolve(ref)
	if !ok {
		return 0
	}
	win := p.ContextOf(model)
	if win <= 0 {
		win = catalog.ContextOf(model)
	}
	if win <= 0 {
		return 0
	}
	// Keep a conservative allowance for the system prompt and serialized
	// message overhead in addition to the requested summary output.
	room := win - compressRoom - compressOutput
	if room <= 0 {
		return 0
	}
	if room > compressInput {
		return compressInput
	}
	return room
}

func cutText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// askSummary asks model, through the gateway as a client would, to
// summarize text: magpie's own ask, as the image describer's is.
func (s *Server) askSummary(ctx context.Context, model, text string) (string, error) {
	ctx, cancel := sideDeadline(ctx, "conversation compression", compressTimeout, compressMost)
	defer cancel()
	req := map[string]any{
		"model":  model,
		"stream": false,
		"messages": []map[string]any{
			{"role": "system", "content": compressSystem},
			{"role": "user", "content": text},
		},
		"max_tokens": 8192,
	}
	body, _ := json.Marshal(req)
	r, err := http.NewRequestWithContext(apiOnlyAsk(ownAsk(magpieChose(ctx))), http.MethodPost, "http://magpie/v1/chat/completions", nil)
	if err != nil {
		return "", err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("User-Agent", "magpie-compress")
	askAsUser(ctx, r.Header)
	release, err := reserveSide(ctx, int64(len(body)), model)
	if err != nil {
		return "", err
	}
	defer release()
	w := httptest.NewRecorder()
	s.serve(w, r, provider.Chat, body)
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	parsed := json.Unmarshal(w.Body.Bytes(), &out) == nil
	if parsed && w.Code < 300 && out.Error == nil && len(out.Choices) > 0 {
		if said := strings.TrimSpace(out.Choices[0].Message.Content); said != "" {
			// a summary that came whole is kept, though what asked for it
			// ended as it came: it was paid for
			return said, nil
		}
	}
	if t, ok := sideTimeout(ctx); ok {
		return "", t
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if !parsed {
		return "", fmt.Errorf("%d, not an answer", w.Code)
	}
	if w.Code >= 300 || out.Error != nil {
		msg := http.StatusText(w.Code)
		if out.Error != nil && out.Error.Message != "" {
			msg = out.Error.Message
		}
		return "", errors.New(msg)
	}
	return "", errors.New("no summary")
}

// compressSystem is what the summary is asked for: the shape Claude Code's
// own /compact leaves, so the account goes on from it as from one of its
// own compactions.
const compressSystem = "You are compacting a conversation so that another assistant can go on from your summary alone. " +
	"Write it in the language the conversation is in, under these headings, and keep every fact that matters: " +
	"the user's goals and constraints, what was done and how, the files and paths touched, what was read or found that matters, " +
	"decisions made, what is still to do, and where it stands now. Be specific: names, commands, numbers. " +
	"Do not add advice, opinions, or anything not in the conversation. At most 2000 words."

// summaryCache keeps the summaries asked already, so a retried turn isn't
// asked again: by the text's hash and the model, for an hour, the latest
// compressKept of them.
var summaryCache struct {
	sync.Mutex
	m map[string]keptSummary
}

type keptSummary struct {
	said string
	at   time.Time
}

const (
	compressKept = 32
	summaryTTL   = time.Hour
)

func compressKey(text, ref string) string {
	h := sha256.Sum256([]byte(ref + "\x00" + text))
	return hex.EncodeToString(h[:])[:24]
}

func cachedSummary(key string) (string, error) {
	summaryCache.Lock()
	defer summaryCache.Unlock()
	s, ok := summaryCache.m[key]
	if !ok || time.Since(s.at) > summaryTTL {
		delete(summaryCache.m, key)
		return "", nil
	}
	return s.said, nil
}

func keepSummary(key, said string) {
	summaryCache.Lock()
	defer summaryCache.Unlock()
	if summaryCache.m == nil {
		summaryCache.m = map[string]keptSummary{}
	}
	if len(summaryCache.m) >= compressKept {
		oldest := ""
		for k, s := range summaryCache.m {
			if oldest == "" || s.at.Before(summaryCache.m[oldest].at) {
				oldest = k
			}
		}
		delete(summaryCache.m, oldest)
	}
	summaryCache.m[key] = keptSummary{said: said, at: time.Now()}
}
