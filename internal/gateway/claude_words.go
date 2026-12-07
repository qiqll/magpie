package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/yetone/magpie/internal/brand"
	"github.com/yetone/magpie/internal/settings"
)

// The bridge's own words (T-303): the fixed text it puts in what a run of
// Claude Code is told, which goes to Anthropic with the conversation. Each
// names no app and no vendor, yet is the same in every request, so the
// owner may say it in words of their own: claude-words.json beside the
// settings, a JSON object of a word's name to its text. Unset, every byte
// is as before. It is read once per process, as the brand is: a change
// takes effect when magpie starts again, and a conversation going on is
// told its history in the new words, so Anthropic's cache of it is
// written once again.
//
// A file with any word refused is not used at all, and each refusal is
// logged: a name that isn't a word, an empty text, a placeholder missing
// or not the word's own, or a name (magpie, the brand, a vendor) the text
// must not say.

// claudeWord is one of the bridge's words: its name in claude-words.json,
// its text before T-303, and the placeholders the text takes, each put in
// as a run's own value ({dir} its folder, {tool} a tool's name, {wait} the
// wait tool's, {call} a call's id, quoted).
type claudeWord struct {
	name  string
	text  string
	takes []string
}

const (
	wEnvElsewhere = iota
	wEnvElsewhereLean
	wEnvUnknown
	wEnvTurns
	wToolChoiceRequired
	wToolChoiceNamed
	wInstructionsTag
	wHistoryTag
	wCurrentTurnTag
	wHistoryIntro
	wCurrentTurnIntro
	wCurrentTurnIntroEarlierImages
	wCurrentTurnIntroBothImages
	wImageNotes
	wPastCalls
	wTextCallsAsk
	wHumanLabel
	wAssistantLabel
	wAnswerAsk
	wAnswerReceived
	wNoTool
	wStillRunning
	wStillRunningNamed
	wordCount
)

// claudeWords are the bridge's words, each at its index above.
var claudeWords = [wordCount]claudeWord{
	wEnvElsewhere:                  {"envElsewhere", envElsewhereText, nil},
	wEnvElsewhereLean:              {"envElsewhereLean", envElsewhereLeanText, nil},
	wEnvUnknown:                    {"envUnknown", envUnknownText, nil},
	wEnvTurns:                      {"envTurns", "Of the environments given in this conversation (working directory, platform, OS, shell, git status), the one whose working directory is {dir} is the one every tool runs in. Any other one describes a computer no tool runs on: don't take a platform, shell or path for a tool call from it. Nothing has changed and there is no need to check.", []string{"{dir}"}},
	wToolChoiceRequired:            {"toolChoiceRequired", "You must call at least one available tool before answering.", nil},
	wToolChoiceNamed:               {"toolChoiceNamed", "You must call the {tool} tool.", []string{"{tool}"}},
	wInstructionsTag:               {"instructionsTag", "external_system_instructions", nil},
	wHistoryTag:                    {"historyTag", "conversation_history", nil},
	wCurrentTurnTag:                {"currentTurnTag", "current_turn", nil},
	wHistoryIntro:                  {"historyIntro", "The conversation so far, each turn of it answered already. Images and files in it were sent with those earlier messages: none of them is new, and none needs answering again.", nil},
	wCurrentTurnIntro:              {"currentTurnIntro", "The turn to answer now:", nil},
	wCurrentTurnIntroEarlierImages: {"currentTurnIntroEarlierImages", "The turn to answer now. Any \"[Image: …]\" notes after it are about the images in the conversation history above, not images sent with this turn.", nil},
	wCurrentTurnIntroBothImages:    {"currentTurnIntroBothImages", "The turn to answer now. Any \"[Image: …]\" notes after it are about the images above in their order: the conversation history's first, then this turn's.", nil},
	wImageNotes:                    {"imageNotes", imageNotesNote, nil},
	wPastCalls:                     {"pastCalls", pastCallsNote, nil},
	wTextCallsAsk:                  {"textCallsAsk", textCallsAsk, nil},
	wHumanLabel:                    {"humanLabel", "Human", nil},
	wAssistantLabel:                {"assistantLabel", "Assistant", nil},
	wAnswerAsk:                     {"answerAsk", "Give your final answer now by calling the {tool} tool, with the answer as its input.", []string{"{tool}"}},
	wAnswerReceived:                {"answerReceived", "Answer received.", nil},
	wNoTool:                        {"noTool", "No tool can be used for this reply. Answer without tools.", nil},
	wStillRunning:                  {"stillRunning", `The tool call is still running in the user's environment. Call {wait} with {"call": {call}} to wait for its result. Do not make the call again.`, []string{"{wait}", "{call}"}},
	wStillRunningNamed:             {"stillRunningNamed", `The {tool} call is still running in the user's environment. Call {wait} with {"call": {call}} to wait for its result. Do not make the call again.`, []string{"{tool}", "{wait}", "{call}"}},
}

// wordPlaceholders are every placeholder a word may take.
var wordPlaceholders = []string{"{dir}", "{tool}", "{wait}", "{call}"}

// wordsNotSaid are names an owner's words must not say, in any case,
// besides magpie's and the brand's: a vendor's or a client's, which the
// text would show Anthropic beside each request.
var wordsNotSaid = []string{"anthropic", "claude", "openai", "chatgpt", "codex", "gpt", "gemini", "google", "deepseek", "kimi", "moonshot", "qwen", "grok", "mistral", "copilot"}

// wordsBrandKnown says the brand is known (brand.Checked), which the
// owner's words are checked against; a test makes it unknown.
var wordsBrandKnown = func() bool {
	_, ok := brand.Checked()
	return ok
}

// wordsFile is the owner's words, beside the settings.
func wordsFile() string { return filepath.Join(settings.Dir(), "claude-words.json") }

var words struct {
	sync.Mutex
	read bool
	own  map[int]string // the owner's words, by index; nil for none
}

// bridgeWord is word w's text: the owner's, else its own. The file is
// read outside the lock, so a slow disk holds no other word; while the
// brand is unknown its words are not checked against it, so they wait
// (the bridge's own are said) and the file is read again next time.
func bridgeWord(w int) string {
	words.Lock()
	read, own := words.read, words.own
	words.Unlock()
	if !read {
		var kept bool
		own, kept = readWords(wordsFile())
		words.Lock()
		if !words.read && kept {
			words.read, words.own = true, own
		}
		words.Unlock()
	}
	if t, ok := own[w]; ok {
		return t
	}
	return claudeWords[w].text
}

// sayBridgeWord is word w with its placeholders put in, from pairs of a
// placeholder and its value, in one pass, so a value is never read again
// for a placeholder.
func sayBridgeWord(w int, pairs ...string) string {
	return strings.NewReplacer(pairs...).Replace(bridgeWord(w))
}

// readWords is the owner's words in the file at path: none when there is
// no file, or when it can't be read or holds a word refused (each logged).
// kept is false while the brand is unknown (brand.Checked) and the file
// has words: they are none for now, to be read again.
func readWords(path string) (own map[int]string, kept bool) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, true
	}
	if err != nil {
		log.Printf("claude words: %s can't be read (%v); the bridge's own words are used", path, err)
		return nil, true
	}
	if !wordsBrandKnown() {
		return nil, false
	}
	own, faults := parseWords(b)
	for _, f := range faults {
		log.Printf("claude words: %s: %s", path, f)
	}
	if len(faults) > 0 {
		log.Printf("claude words: %s is not used; the bridge's own words are", path)
		return nil, true
	}
	return own, true
}

// parseWords is the words b gives, and why each one refused is.
func parseWords(b []byte) (map[int]string, []string) {
	var in map[string]string
	if err := json.Unmarshal(b, &in); err != nil {
		return nil, []string{"not a JSON object of a word's name to its text: " + err.Error()}
	}
	names := make([]string, 0, len(in))
	for n := range in {
		names = append(names, n)
	}
	sort.Strings(names)
	own := map[int]string{}
	var faults []string
	for _, n := range names {
		w := slices.IndexFunc(claudeWords[:], func(c claudeWord) bool { return c.name == n })
		if w < 0 {
			faults = append(faults, fmt.Sprintf("%q is not one of the bridge's words", n))
			continue
		}
		if why := wordFault(w, in[n]); why != "" {
			faults = append(faults, fmt.Sprintf("%s: %s", n, why))
			continue
		}
		own[w] = in[n]
	}
	if len(faults) == 0 {
		faults = apartFaults(own)
	}
	return own, faults
}

// apartFaults is why the words own and the bridge's together can't tell
// a run's parts apart: two tags or the two labels the same, or a word that
// writes a tag out, which would open or close a part where none is.
func apartFaults(own map[int]string) []string {
	say := func(w int) string {
		if t, ok := own[w]; ok {
			return t
		}
		return claudeWords[w].text
	}
	var faults []string
	tags := []int{wInstructionsTag, wHistoryTag, wCurrentTurnTag}
	for i, a := range tags {
		for _, b := range tags[i+1:] {
			if strings.EqualFold(say(a), say(b)) {
				faults = append(faults, fmt.Sprintf("%s and %s are the same tag", claudeWords[a].name, claudeWords[b].name))
			}
		}
	}
	if strings.EqualFold(strings.TrimSpace(say(wHumanLabel)), strings.TrimSpace(say(wAssistantLabel))) {
		faults = append(faults, "humanLabel and assistantLabel are the same")
	}
	for w := range wordCount {
		t, ok := own[w]
		if !ok || slices.Contains(tags, w) {
			continue
		}
		for _, tag := range tags {
			if low := strings.ToLower(t); strings.Contains(low, "<"+strings.ToLower(say(tag))+">") || strings.Contains(low, "</"+strings.ToLower(say(tag))+">") {
				faults = append(faults, fmt.Sprintf("%s: it writes the tag %s out", claudeWords[w].name, say(tag)))
			}
		}
	}
	return faults
}

// wordFault is why t can't be word w's text, or "".
func wordFault(w int, t string) string {
	c := claudeWords[w]
	if strings.TrimSpace(t) == "" {
		return "the text is empty"
	}
	switch w {
	case wInstructionsTag, wHistoryTag, wCurrentTurnTag:
		if !tagName(t) {
			return "a tag is a letter, then letters, digits or _"
		}
	case wHumanLabel, wAssistantLabel:
		if strings.ContainsAny(t, "\r\n:") {
			return "a label is one line, with no :"
		}
	}
	for _, p := range wordPlaceholders {
		has := strings.Contains(t, p)
		switch {
		case slices.Contains(c.takes, p) && !has:
			return "it has no " + p + ", which this word must say"
		case !slices.Contains(c.takes, p) && has:
			return p + " is not this word's to say"
		}
	}
	if n := notNeutral(t); n != "" {
		return fmt.Sprintf("it says %q, which goes to Anthropic", n)
	}
	return ""
}

// tagName says t can name an XML-like tag.
func tagName(t string) bool {
	for i, r := range t {
		letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
		if !letter && (i == 0 || (r < '0' || r > '9') && r != '_') {
			return false
		}
	}
	return t != ""
}

// notNeutral is a name t says that it must not, or "": magpie's or a
// vendor's in any word, a brand's as a word of its own (a brand may be a
// common word, as tools, and "toolset" says none). Characters with no
// width are taken out and full-width letters read as ASCII first, so
// neither hides a name.
func notNeutral(t string) string {
	t = plainLetters(t)
	low := strings.ToLower(t)
	if strings.Contains(low, brand.Default) {
		return brand.Default
	}
	for _, b := range brand.Both() {
		if saysWord(t, b) {
			return b
		}
	}
	for _, n := range wordsNotSaid {
		if strings.Contains(low, n) {
			return n
		}
	}
	return ""
}

// saysWord says t has the lower-case w, in any case, as a word of its
// own: no letter goes on it on either side, unless at a change of case
// (toolsHistory, myTools). A digit or _ beside it ends it too
// (tools_history, tools2), as they are in a tag.
func saysWord(t, w string) bool {
	low := strings.ToLower(t)
	letter := func(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
	upper := func(c byte) bool { return c >= 'A' && c <= 'Z' }
	for i := 0; ; {
		j := strings.Index(low[i:], w)
		if j < 0 {
			return false
		}
		at, end := i+j, i+j+len(w)
		starts := at == 0 || !letter(t[at-1]) || !upper(t[at-1]) && upper(t[at])
		ends := end == len(t) || !letter(t[end]) || upper(t[end]) && !upper(t[end-1])
		if starts && ends {
			return true
		}
		i = at + 1
	}
}

// plainLetters is t with its characters of no width (format characters,
// as a zero-width space) taken out, and its full-width ASCII as ASCII.
func plainLetters(t string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Cf, r):
			return -1
		case r >= 0xFF01 && r <= 0xFF5E:
			return r - 0xFEE0
		}
		return r
	}, t)
}

// setWordsForTest makes own (by name) the owner's words until the test
// ends; a name that isn't a word fails it.
func setWordsForTest(t interface {
	Helper()
	Fatalf(string, ...any)
	Cleanup(func())
}, own map[string]string) {
	t.Helper()
	m := map[int]string{}
	for n, text := range own {
		w := slices.IndexFunc(claudeWords[:], func(c claudeWord) bool { return c.name == n })
		if w < 0 {
			t.Fatalf("%q is not one of the bridge's words", n)
		}
		m[w] = text
	}
	words.Lock()
	wasRead, wasOwn := words.read, words.own
	words.read, words.own = true, m
	words.Unlock()
	t.Cleanup(func() {
		words.Lock()
		words.read, words.own = wasRead, wasOwn
		words.Unlock()
	})
}

// quotedCall is a call's id as the stillRunning words put it in: quoted,
// as %q quotes it.
func quotedCall(id string) string { return strconv.Quote(id) }
