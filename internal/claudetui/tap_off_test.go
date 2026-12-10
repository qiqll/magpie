package claudetui

import (
	"strings"
	"testing"
)

// A reply with the tap telling nothing logs why, once a run: Claude Code
// never loaded tap.js (2.1.339 and later ignore BUN_OPTIONS' preload), or
// it found no Bun.FetchSession. A tap that is on logs nothing.
func TestTapOffSaysWhyOnce(t *testing.T) {
	old := tapLog
	t.Cleanup(func() { tapLog = old })
	for _, c := range []struct{ first, want string }{
		{"", "BUN_OPTIONS --preload, which 2.1.339 and later"},
		{`{"tap":"none"}`, "no Bun.FetchSession"},
		{`{"tap":"on"}`, ""},
	} {
		var said []string
		tapLog = func(s string) { said = append(said, s) }
		l := &lines{}
		tp, write := testTap(t, l)
		tr := newTranslator(l)
		tr.tap = tp
		if c.first != "" {
			write(c.first)
		}
		tr.row(whole("msg_1"))
		tr.row(whole("msg_2"))
		if c.want == "" {
			if len(said) != 0 {
				t.Errorf("%q: said %q", c.first, said)
			}
			continue
		}
		if len(said) != 1 || !strings.Contains(said[0], c.want) || !strings.Contains(said[0], "5-hour or 7-day allowance") {
			t.Errorf("%q: said %q; want one line with %q", c.first, said, c.want)
		}
	}
}
