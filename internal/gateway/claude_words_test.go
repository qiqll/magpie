package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/brand"
)

// forgetWords has the bridge read claude-words.json again on its next word,
// until the test ends.
func forgetWords(t *testing.T) {
	t.Helper()
	words.Lock()
	wasRead, wasOwn := words.read, words.own
	words.read, words.own = false, nil
	words.Unlock()
	t.Cleanup(func() {
		words.Lock()
		words.read, words.own = wasRead, wasOwn
		words.Unlock()
	})
}

// With no claude-words.json, every place the bridge's words go is what it
// was before T-303, byte for byte: the cases rendered at START_SHA.
func TestClaudeWordsUnsetAsBefore(t *testing.T) {
	fresh(t)
	defer brand.SetForTest("")()
	forgetWords(t)
	want, err := os.ReadFile(filepath.Join("testdata", "claude_words_default.txt"))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(wordsCases(t), "\n\n") + "\n"
	if got != string(want) {
		gl, wl := strings.Split(got, "\n"), strings.Split(string(want), "\n")
		for i := range min(len(gl), len(wl)) {
			if gl[i] != wl[i] {
				t.Fatalf("line %d differs:\n got %q\nwant %q", i+1, gl[i], wl[i])
			}
		}
		t.Fatalf("%d lines, want %d", len(gl), len(wl))
	}
	words.Lock()
	read, own := words.read, words.own
	words.Unlock()
	if !read || own != nil {
		t.Fatalf("with no file the words read %v, own %v", read, own)
	}
	// the old names are still the words' own text
	for name, pair := range map[string][2]string{
		"historyOpen":  {historyOpen, historyOpening()},
		"historyClose": {historyClose, currentTurnOpen(nil, 0)},
		"envElsewhere": {envElsewhereNote, envNote(&Request{envElsewhere: true})},
		"envLean":      {envElsewhereLeanNote, envNote(&Request{envElsewhere: true, leanPrompt: true})},
		"envUnknown":   {envUnknownNote, envNote(&Request{envUnknown: true})},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s is %q, said %q", name, pair[0], pair[1])
		}
	}
}

// ownWord is a neutral text for word w that has each placeholder it takes,
// and the mark that shows where it went.
func ownWord(w int) (text, mark string) {
	mark = fmt.Sprintf("zqword%d", w)
	switch w {
	case wInstructionsTag, wHistoryTag, wCurrentTurnTag, wHumanLabel, wAssistantLabel:
		return mark, mark
	}
	text = mark + " said here"
	for _, p := range claudeWords[w].takes {
		text += " " + p
	}
	return text, mark
}

// Each of the bridge's words, set in claude-words.json, is said in its
// place instead of the bridge's own, its placeholders put in, and nothing
// else changes; a word added to claudeWords is tested here with no more
// code, and one no case reaches fails.
func TestClaudeWordsEachSaidOnItsWay(t *testing.T) {
	fresh(t)
	defer brand.SetForTest("")()
	base := strings.Join(wordsCases(t), "\n\n")
	for w := range wordCount {
		if w == wTextCallsAsk {
			continue // told on the run's stdin: TestClaudeWordsTextCallsAskTold
		}
		c := claudeWords[w]
		t.Run(c.name, func(t *testing.T) {
			text, mark := ownWord(w)
			if why := wordFault(w, text); why != "" {
				t.Fatalf("the test's own text is refused: %s", why)
			}
			setWordsForTest(t, map[string]string{c.name: text})
			got := strings.Join(wordsCases(t), "\n\n")
			if !strings.Contains(got, mark) {
				t.Fatalf("%s's text is said nowhere", c.name)
			}
			if got == base {
				t.Fatal("nothing changed")
			}
			for _, p := range wordPlaceholders {
				if strings.Contains(got, p) {
					t.Fatalf("%s was said with %s in it", c.name, p)
				}
			}
			// a placeholder is put in as the run's value
			switch w {
			case wEnvTurns:
				if !strings.Contains(got, mark+" said here /home/u/proj") {
					t.Fatalf("no folder put in:\n%s", got)
				}
			case wToolChoiceNamed:
				if !strings.Contains(got, mark+" said here "+bridgeName("read")) {
					t.Fatalf("no tool put in:\n%s", got)
				}
			case wAnswerAsk:
				if !strings.Contains(got, mark+" said here "+answerToolName) {
					t.Fatalf("no tool put in:\n%s", got)
				}
			case wStillRunning, wStillRunningNamed:
				if !strings.Contains(got, `magpie_wait \"toolu_\\\"1\\\"\"`) {
					t.Fatalf("no wait tool or call put in:\n%s", got)
				}
			}
		})
	}
}

// A run whose reply wrote its calls as text is told the owner's words for
// it, on its stdin.
func TestClaudeWordsTextCallsAskTold(t *testing.T) {
	defer brand.SetForTest("")()
	setWordsForTest(t, map[string]string{"textCallsAsk": "Make those calls with the tools themselves."})
	run := &subscriptionRun{}
	told := stdinOf(t, run)
	lines := append(textCallTurn("msg_text", "Now.\n", reportedPlanCall+"\n"), realCallTurn...)
	claudeReply(t, run, lines, true)
	asks := told()
	if len(asks) != 1 || !strings.Contains(asks[0], `"text":"Make those calls with the tools themselves."`) || strings.Contains(asks[0], "instead of calling") {
		t.Fatalf("the run was told %q", asks)
	}
}

// A file with a word that isn't the bridge's to say is not used at all,
// and why is logged: a name that is no word, an empty text, a placeholder
// missing or another word's, magpie's name in any case, the brand as a
// word, a vendor's name, a tag or a label that can't be one.
func TestClaudeWordsRefused(t *testing.T) {
	defer brand.SetForTest("tools")()
	good := `"noTool":"Answer in words this time."`
	for name, c := range map[string]struct{ file, why string }{
		"not a word":          {`{"noTools":"Answer in words."}`, `"noTools" is not one of the bridge's words`},
		"empty":               {`{"answerReceived":"  "}`, "the text is empty"},
		"placeholder missing": {`{"envTurns":"The tools run in the folder named first."}`, "it has no {dir}"},
		"two missing":         {`{"stillRunningNamed":"The {tool} call goes on. Wait for it with {wait}."}`, "it has no {call}"},
		"not its placeholder": {`{"envUnknown":"Tools run in {dir}, not here."}`, "{dir} is not this word's to say"},
		"magpie":              {`{"pastCalls":"Lines MagPie wrote above."}`, `it says "magpie"`},
		"the brand":           {`{"noTool":"Use no tools now."}`, `it says "tools"`},
		"a vendor":            {`{"imageNotes":"Notes after it are Claude's own."}`, `it says "claude"`},
		"a vendor's model":    {`{"answerAsk":"Give gpt-like answers with {tool}."}`, `it says "gpt"`},
		"bad tag":             {`{"historyTag":"conversation history"}`, "a tag is a letter"},
		"tag with a digit":    {`{"currentTurnTag":"1turn"}`, "a tag is a letter"},
		"label with colon":    {`{"humanLabel":"User:"}`, "a label is one line"},
		"label on two lines":  {`{"assistantLabel":"A\nB"}`, "a label is one line"},
		"not JSON":            {`{"noTool": 3}`, "not a JSON object"},
	} {
		t.Run(name, func(t *testing.T) {
			file := c.file
			if c.why != "not a JSON object" {
				file = strings.Replace(file, "{", "{"+good+",", 1)
			}
			path := filepath.Join(t.TempDir(), "claude-words.json")
			if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })
			if own := readWords(path); own != nil {
				t.Fatalf("%s was used: %v", file, own)
			}
			if !strings.Contains(logs.String(), c.why) || !strings.Contains(logs.String(), "is not used") {
				t.Fatalf("the log says:\n%s", logs.String())
			}
		})
	}
	// the brand is refused as a word of its own only: a common word is a
	// brand's, and "toolset" says none
	if why := wordFault(wNoTool, "No toolset can be used for this reply."); why != "" {
		t.Fatalf("a text with the brand inside a word was refused: %s", why)
	}
	// a word set as the bridge has it is taken, with its placeholders
	own, faults := parseWords([]byte(`{"envTurns":"The one in {dir} is where every one runs.","stillRunning":"Still going. Call {wait} with {\"call\": {call}}."}`))
	if len(faults) != 0 || own[wEnvTurns] == "" || own[wStillRunning] == "" {
		t.Fatalf("own %v, faults %v", own, faults)
	}
}

// claude-words.json beside the settings is read once, on the first word
// the bridge says: the words in it are said, and a change to it waits for
// magpie to start again. A file that can't be read leaves the bridge's
// own words.
func TestClaudeWordsReadOnceFromTheFile(t *testing.T) {
	fresh(t)
	defer brand.SetForTest("")()
	forgetWords(t)
	if err := os.MkdirAll(filepath.Dir(wordsFile()), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(own map[string]string) {
		b, _ := json.Marshal(own)
		if err := os.WriteFile(wordsFile(), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(map[string]string{"humanLabel": "User", "historyTag": "earlier_turns"})
	blocks, err := renderClaudePrompt(&Request{Messages: []Message{
		{Role: "user", Parts: []Part{{Kind: Text, Text: "a"}}},
		{Role: "assistant", Parts: []Part{{Kind: Text, Text: "b"}}},
		{Role: "user", Parts: []Part{{Kind: Text, Text: "c"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var got string
	for _, b := range blocks {
		s, _ := b["text"].(string)
		got += s
	}
	if !strings.Contains(got, "<earlier_turns>") || !strings.Contains(got, "</earlier_turns>") || !strings.Contains(got, "User: a") ||
		strings.Contains(got, "Human:") || strings.Contains(got, "conversation_history") || !strings.Contains(got, "Assistant: b") {
		t.Fatalf("the prompt:\n%s", got)
	}
	write(map[string]string{"humanLabel": "Person"})
	if l := bridgeWord(wHumanLabel); l != "User" {
		t.Fatalf("a change was read at once: %q", l)
	}

	forgetWords(t)
	if err := os.WriteFile(wordsFile(), []byte(`{"humanLabel":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if l := bridgeWord(wHumanLabel); l != "Human" {
		t.Fatalf("a half-written file gave %q", l)
	}
}
