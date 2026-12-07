// Package brand is the word magpie names itself by where a vendor sees
// it: the Claude subscription bridge's MCP server and its tools' prefix
// (mcp__<brand>__), the folders a run of Claude Code works and writes in,
// the place of an answer's schema and the tools magpie adds under a name
// of its own (T-301). Settings' brand sets it; unset, it is Default, and
// every byte sent is what it was before brand was there.
//
// It is read once, the first time it is asked: the bridge's live runs and
// saved sessions name tools under the brand they started with, so a
// change takes effect when magpie starts again, with none of them left.
package brand

import (
	"log"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/settings"
)

// Default is the brand when settings name none, or one Valid refuses:
// magpie's own name, as every name it gives was before brand.
const Default = "magpie"

// Most is how long a brand may be. Claude Code takes an MCP tool's whole
// name in 64 characters, mcp__<brand>__ included.
const Most = 16

var (
	mu   sync.Mutex
	name string // "" until read
)

// Name is the brand: settings' brand when Valid, else Default.
func Name() string {
	mu.Lock()
	defer mu.Unlock()
	if name == "" {
		name = read()
	}
	return name
}

// IsDefault says the brand is Default, every name as before.
func IsDefault() bool { return Name() == Default }

func read() string {
	b := strings.TrimSpace(settings.Load().Brand)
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

// Legacy are the names a brand's runs may meet from before it was set:
// Default's, wherever Name isn't Default. Saved sessions and folders made
// under Default are still magpie's own.
func Legacy() []string {
	if n := Name(); n != Default {
		return []string{Default}
	}
	return nil
}

// Both is Name, then Legacy: every brand magpie's own names may carry.
func Both() []string { return append([]string{Name()}, Legacy()...) }

// SetForTest makes the brand b (Default for "") until the func it returns
// is called, which puts back the one before. For tests in other packages.
func SetForTest(b string) func() {
	mu.Lock()
	was := name
	if b == "" {
		b = Default
	}
	name = b
	mu.Unlock()
	return func() {
		mu.Lock()
		name = was
		mu.Unlock()
	}
}
