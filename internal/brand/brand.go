// Package brand is the word magpie names itself by where a vendor sees
// it: the Claude subscription bridge's MCP server and its tools' prefix
// (mcp__<brand>__), the folders a run of Claude Code works and writes in,
// the place of an answer's schema and the tools magpie adds under a name
// of its own (T-301). Settings' brand sets it; unset, it is Default, and
// every byte sent is what it was before brand was there.
//
// It is read once, the first time settings are read whole: the bridge's
// live runs and saved sessions name tools under the brand they started
// with, so a change takes effect when magpie starts again. Each brand
// used is remembered (Legacy), so what magpie made under one is still its
// own under the next.
package brand

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/lazyre"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/steady"
)

// Default is the brand when settings name none, or one Valid refuses:
// magpie's own name, as every name it gives was before brand.
const Default = "magpie"

// Most is how long a brand may be. Claude Code takes an MCP tool's whole
// name in 64 characters, mcp__<brand>__ included.
const Most = 16

// usedMost is how many brands besides Default are remembered.
const usedMost = 8

var (
	mu     sync.Mutex
	name   string   // "" until settings were read whole
	used   []string // the brands used before, besides Default (usedPath)
	warned bool     // an unreadable settings.json was logged
)

// Name is the brand: settings' brand when Valid, else Default. While
// settings.json can't be read whole it is Default for now (Checked).
func Name() string {
	n, _ := Checked()
	return n
}

// Checked is Name, and whether settings were read: false while
// settings.json is there but can't be read whole, which leaves the brand
// unknown, never taken for Default. Asked again, it reads them again.
func Checked() (string, bool) {
	mu.Lock()
	defer mu.Unlock()
	if name != "" {
		return name, true
	}
	s, err := settings.LoadChecked()
	if err != nil {
		if !warned {
			warned = true
			log.Printf("brand: settings can't be read (%v); %q is used until they can", err, Default)
		}
		return Default, false
	}
	name = of(s.Brand)
	used = remember(name)
	return name, true
}

// IsDefault says the brand is Default, every name as before.
func IsDefault() bool { return Name() == Default }

// of is the brand settings' value b gives.
func of(b string) string {
	b = strings.TrimSpace(b)
	if b == "" {
		return Default
	}
	if !Valid(b) {
		log.Printf("brand: %q in settings is not a brand (a lower-case letter, then lower-case letters or digits, %d at most); %q is used", b, Most, Default)
		return Default
	}
	return b
}

// Valid says b can name an MCP server, a folder and a URL scheme alike: a
// lower-case letter, then lower-case letters or digits, Most at most.
func Valid(b string) bool {
	if b == "" || len(b) > Most || b[0] < 'a' || b[0] > 'z' {
		return false
	}
	for _, r := range b {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// usedPath is the file of the brands used, beside the settings.
func usedPath() string { return filepath.Join(settings.Dir(), "brands-used.json") }

// remember is the brands used before now, n among them from here on: the
// file read (unreadable is none), and written again when n is new to it.
func remember(n string) []string {
	var was []string
	if b, err := os.ReadFile(usedPath()); err == nil && json.Unmarshal(b, &was) == nil {
		was = slices.DeleteFunc(was, func(b string) bool { return !Valid(b) || b == Default })
	} else {
		was = nil
	}
	if n == Default || slices.Contains(was, n) {
		return was
	}
	now := append(slices.Clone(was), n)
	if len(now) > usedMost {
		now = now[len(now)-usedMost:]
	}
	if b, err := json.Marshal(now); err == nil {
		if os.MkdirAll(filepath.Dir(usedPath()), 0o700) != nil || steady.WriteFile(usedPath(), b, 0o600) != nil {
			log.Printf("brand: %q not remembered among the brands used", n)
		}
	}
	return now
}

// Legacy are the brands other than Name that magpie's own names may carry
// from before: Default, and each brand used before (remember). What was
// made under them is still magpie's own.
func Legacy() []string {
	n := Name()
	mu.Lock()
	defer mu.Unlock()
	var out []string
	for _, b := range append([]string{Default}, used...) {
		if b != n && !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	return out
}

// Both is Name, then Legacy: every brand magpie's own names may carry.
func Both() []string { return append([]string{Name()}, Legacy()...) }

// magpieWord is magpie's name, in any case.
var magpieWord = lazyre.New(`(?i)magpie`)

// Say is s, words or a name magpie gives itself where another party sees
// them (a User-Agent, an MCP client's name, a line of its own in a
// model's conversation), with each "magpie" in it, in any case, said as
// the brand in that case: "Magpie" as "Tools", "MAGPIE" as "TOOLS"
// (T-302). While the brand is Default s is as it is, byte for byte.
func Say(s string) string {
	n := Name()
	if n == Default {
		return s
	}
	return magpieWord.ReplaceAllStringFunc(s, func(w string) string {
		switch {
		case w == strings.ToUpper(w):
			return strings.ToUpper(n)
		case w[0] >= 'A' && w[0] <= 'Z':
			return strings.ToUpper(n[:1]) + n[1:]
		}
		return n
	})
}

func init() {
	// catalog lists models with a User-Agent of magpie's name, and
	// can't ask the brand itself (settings, which brand reads, imports it)
	catalog.UserAgent = func() string { return Say("magpie") }
}

// SetForTest makes the brand b (Default for "") with no brand used before
// it, until the func it returns is called, which puts back the ones
// before. For tests in other packages.
func SetForTest(b string) func() {
	mu.Lock()
	wasName, wasUsed := name, used
	if b == "" {
		b = Default
	}
	name, used = b, nil
	mu.Unlock()
	return func() {
		mu.Lock()
		name, used = wasName, wasUsed
		mu.Unlock()
	}
}
