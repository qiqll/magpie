package gateway

// The account a Claude subscription conversation goes on on, kept past
// magpie's end (T-360). A run is a Claude Code process of this magpie's,
// and a restart — an update's, a crash's — ends it, so the conversation's
// next turn starts a new one. Affinity keeps a conversation where its
// cache is worth keeping, which a conversation too short to cache, one
// gone cold, or the first turn after a restart is not (no-cache, cold,
// first): routing would hand the turn to whoever it puts first, and the
// whole conversation would be written to another account's cache, though
// the account that answered it is still signed in and may hold its run's
// saved session.
//
// The file is claude-affinity.json beside the settings: each
// conversation's id and model, the account that answered it (the provider
// and the account's user), and when. Nothing of the conversation itself is
// kept, and a record is a hint as affinity's stick is: an account removed,
// resting, all but used up, or listed after another's fallback is not
// preferred, routing going on as it would, and the answer writes the
// account that served the turn.

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/steady"
)

const (
	// claudeAffinityKeep is how long a conversation's account is
	// remembered, counted from its last answer: as long as affinity keeps
	// one (stickKeep), since a task is often picked up again after a
	// weekend or a week.
	claudeAffinityKeep = stickKeep
	// claudeAffinityKept is how many conversations, the latest, are kept
	// on disk.
	claudeAffinityKept = sticksKept
)

// claudeAffinityEntry is a conversation's account as the file has it.
type claudeAffinityEntry struct {
	Provider string    `json:"provider"`
	Account  string    `json:"account"`
	Model    string    `json:"model,omitempty"`
	At       time.Time `json:"at"`
}

// claudeAffinity is the conversations' accounts, and the file as last read
// or written: another magpie's writes (the one handing over to this one)
// are read again when a conversation is missed.
var claudeAffinity = struct {
	sync.Mutex
	m    map[string]claudeAffinityEntry
	from string
	mod  time.Time
}{m: map[string]claudeAffinityEntry{}}

func claudeAffinityPath() string {
	return filepath.Join(filepath.Dir(provider.Path()), "claude-affinity.json")
}

// claudeAffinityKey is the conversation and model a turn is kept for:
// affinityID's, and a Claude Code subagent's apart from its lead's, as
// stickKey keeps them (under the session's key, a subagent's answer would
// take the lead's account over). The model is the key's too, as it is the
// stick's (a conversation's affinity is to one model: another's cache is
// its own), so a turn moved to another model goes by routing as it did.
func claudeAffinityKey(model string, in http.Header, body []byte) string {
	key := model + "\x00" + affinityID(in, body)
	if sub := subOf(in); sub != "" {
		key += "|agent:" + sub
	}
	return key
}

// loadClaudeAffinity reads the file again when it changed since this magpie
// last read it: after a restart, or written by the magpie handing over. A
// file that can't be read whole is unknown: nothing is taken from it. A
// record older than claudeAffinityKeep is let go. Called with
// claudeAffinity held.
func loadClaudeAffinity() {
	path := claudeAffinityPath()
	fi, err := os.Stat(path)
	if claudeAffinity.from != "" && path != claudeAffinity.from {
		// another home, another magpie's file: what was read under the one
		// before is no part of this one (a test's HOME, a moved settings
		// folder)
		claudeAffinity.m = map[string]claudeAffinityEntry{}
		claudeAffinity.from, claudeAffinity.mod = path, time.Time{}
	}
	if err != nil || fi.ModTime().Equal(claudeAffinity.mod) {
		return
	}
	claudeAffinity.from, claudeAffinity.mod = path, fi.ModTime()
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var saved map[string]claudeAffinityEntry
	if decodeJSON(data, &saved) != nil {
		return
	}
	now := time.Now()
	for key, e := range saved {
		if e.Provider == "" || e.Account == "" || now.Sub(e.At) > claudeAffinityKeep {
			continue // no account: its own magpie forgot it, and the file carries none
		}
		if old, ok := claudeAffinity.m[key]; ok && !old.At.Before(e.At) {
			continue
		}
		claudeAffinity.m[key] = e
	}
}

// claudeAnswered is the account that answered conv last, while its record is
// kept.
func claudeAnswered(conv string) (claudeAffinityEntry, bool) {
	claudeAffinity.Lock()
	defer claudeAffinity.Unlock()
	loadClaudeAffinity()
	e, ok := claudeAffinity.m[conv]
	if !ok || e.Account == "" || time.Since(e.At) > claudeAffinityKeep {
		return claudeAffinityEntry{}, false
	}
	return e, true
}

// claudeAnswers has conv go on as answered by p's account, of model: the
// next turn comes back to it after a restart too, while the account can
// take it. Nothing is written for an account with no user, and nothing for
// another agent's account: a conversation is kept to a Claude
// subscription's.
func claudeAnswers(conv, model string, p provider.Provider) {
	if conv == "" || p.Account == nil || p.Account.Agent != "claude" || p.Account.User == "" {
		return
	}
	now := time.Now()
	claudeAffinity.Lock()
	loadClaudeAffinity()
	was, had := claudeAffinity.m[conv]
	claudeAffinity.m[conv] = claudeAffinityEntry{Provider: p.ID, Account: p.Account.User, Model: model, At: now}
	if len(claudeAffinity.m) > claudeAffinityKept {
		// the expired first, then the oldest, so the file stays bounded
		for key, e := range claudeAffinity.m {
			if now.Sub(e.At) > claudeAffinityKeep {
				delete(claudeAffinity.m, key)
			}
		}
		for len(claudeAffinity.m) > claudeAffinityKept {
			oldest, at := "", time.Time{}
			for key, e := range claudeAffinity.m {
				if oldest == "" || e.At.Before(at) {
					oldest, at = key, e.At
				}
			}
			if oldest == "" {
				break
			}
			delete(claudeAffinity.m, oldest)
		}
	}
	claudeAffinity.Unlock()
	if had && was.Account != "" && !(was.Provider == p.ID && strings.EqualFold(was.Account, p.Account.User)) {
		log.Printf("claude: conversation's account switched from=%s to=%s", provider.LogName(logSafe(was.Account)), provider.LogName(logSafe(p.Account.User)))
	}
	noteClaudeAffinity()
}

// claudeUnanswered forgets conv's account, when p's account answered it,
// as its reply broke off: the agent's retry goes by routing again, as it
// does with the stick (unanswered), not back to the one that just broke off.
// The forget is a record with no account, kept in memory so a save's reload
// of the file doesn't read the old one back; the file is written without it.
func claudeUnanswered(conv string, p provider.Provider) {
	if conv == "" || p.Account == nil || p.Account.Agent != "claude" {
		return
	}
	claudeAffinity.Lock()
	loadClaudeAffinity()
	e, ok := claudeAffinity.m[conv]
	ok = ok && e.Account != "" && e.Provider == p.ID && strings.EqualFold(e.Account, p.Account.User)
	if ok {
		claudeAffinity.m[conv] = claudeAffinityEntry{At: time.Now()}
	}
	claudeAffinity.Unlock()
	if ok {
		noteClaudeAffinity()
	}
}

// claudeStays puts first the account that answered conv, from the record
// that outlives magpie, when it can take the turn: routing's own order
// stands for an account gone from the candidates (removed, turned off, its
// model left out), resting, held back, all but used up, put behind another
// for its credits, or one of a fallback's. It says whether it moved one.
func claudeStays(conv string, cs []candidate, pl planned) ([]candidate, planned, bool) {
	e, ok := claudeAnswered(conv)
	if !ok {
		return cs, pl, false
	}
	at := -1
	for i, c := range cs {
		if c.p.Account == nil || c.p.Account.Agent != "claude" || c.p.ID != e.Provider || !strings.EqualFold(c.p.Account.User, e.Account) {
			continue
		}
		if e.Model != "" && c.model != e.Model {
			continue
		}
		at = i
		break
	}
	if at < 0 {
		return cs, pl, false
	}
	if len(pl.order) < len(cs) {
		// a planned order shorter than the candidates (T-375): the missing
		// ones have no weight of their own, never lose the account kept
		order := make([]Weighed, len(cs))
		copy(order, pl.order)
		pl.order = order
	}
	if at >= len(pl.order) {
		return cs, pl, false
	}
	w := pl.order[at]
	switch {
	case w.Rest != nil, w.Aside, w.Reserve > 0, w.Fallback, w.StandIn, w.Unlisted, w.Barred, w.Capped > 0, w.Lapsed != "":
		return cs, pl, false
	case w.Known && w.Used >= provider.SpentShareOf(cs[at].p.Routing) && !w.CreditsFirst:
		// all but used up, and another has room: it goes as routing put it
		return cs, pl, false
	case busyBehind(pl.order, at):
		return cs, pl, false
	}
	if at == 0 {
		return cs, pl, true
	}
	cs = append(append([]candidate{cs[at]}, cs[:at]...), cs[at+1:]...)
	pl.order = append(append([]Weighed{pl.order[at]}, pl.order[:at]...), pl.order[at+1:]...)
	for j := range pl.order {
		pl.order[j].Turn = false
	}
	return cs, pl, true
}

// claudeAffinitySaving keeps one write of the file at a time, the latest
// last.
var claudeAffinitySaving sync.Mutex

// claudeAffinityFlushAfter is how long an answer waits before the file is
// written: what is answered meanwhile goes in the same write, as affinity's
// sticks are written (sticksFlushAfter). In a test binary it is 0, the file
// written at once, so a write left waiting cannot outlive the test.
var claudeAffinityFlushAfter = func() time.Duration {
	if testing.Testing() {
		return 0
	}
	return 2 * time.Second
}()

// claudeAffinityFlush is the write noteClaudeAffinity has waiting, for the
// file at path.
var claudeAffinityFlush struct {
	sync.Mutex
	pending bool
	path    string
}

// noteClaudeAffinity has the file written within claudeAffinityFlushAfter:
// what this magpie answered is in memory at once.
func noteClaudeAffinity() {
	if claudeAffinityFlushAfter <= 0 {
		saveClaudeAffinity()
		return
	}
	path := claudeAffinityPath()
	claudeAffinityFlush.Lock()
	if claudeAffinityFlush.pending && claudeAffinityFlush.path == path {
		claudeAffinityFlush.Unlock()
		return
	}
	claudeAffinityFlush.pending, claudeAffinityFlush.path = true, path
	claudeAffinityFlush.Unlock()
	time.AfterFunc(claudeAffinityFlushAfter, func() { flushClaudeAffinityAt(path) })
}

// flushClaudeAffinity writes what noteClaudeAffinity has waiting: the
// gateway calls it as it ends, so the magpie handed over to, or the next
// start, reads it.
func flushClaudeAffinity() { flushClaudeAffinityAt(claudeAffinityPath()) }

// FlushClaudeAffinity is flushClaudeAffinity, for magpie ending on a signal
// before the gateway's own end.
func FlushClaudeAffinity() { flushClaudeAffinity() }

// flushClaudeAffinityAt is flushClaudeAffinity for the file at path: one
// waiting for another (a test's HOME before this one's) is dropped.
func flushClaudeAffinityAt(path string) {
	claudeAffinityFlush.Lock()
	if !claudeAffinityFlush.pending || claudeAffinityFlush.path != path {
		claudeAffinityFlush.Unlock()
		return
	}
	pending := path == claudeAffinityPath()
	claudeAffinityFlush.pending = false
	claudeAffinityFlush.Unlock()
	if pending {
		saveClaudeAffinity()
	}
}

// saveClaudeAffinity writes the latest conversations' accounts to the file,
// only for this user to read. The file is read again first: the magpie
// handing over answers beside this one, and a save made from what was in
// memory alone would write its answers out.
func saveClaudeAffinity() {
	claudeAffinitySaving.Lock()
	defer claudeAffinitySaving.Unlock()
	claudeAffinityFlush.Lock()
	if claudeAffinityFlush.path == claudeAffinityPath() {
		claudeAffinityFlush.pending = false // this write is the one waiting
	}
	claudeAffinityFlush.Unlock()
	now := time.Now()
	type kept struct {
		key string
		e   claudeAffinityEntry
	}
	var ks []kept
	claudeAffinity.Lock()
	loadClaudeAffinity()
	for key, e := range claudeAffinity.m {
		if e.Account == "" || now.Sub(e.At) > claudeAffinityKeep {
			// a forget: the file carries none, and the next start reads none
			continue
		}
		ks = append(ks, kept{key, e})
	}
	claudeAffinity.Unlock()
	slices.SortFunc(ks, func(a, b kept) int { return b.e.At.Compare(a.e.At) })
	ks = ks[:min(len(ks), claudeAffinityKept)]
	out := make(map[string]claudeAffinityEntry, len(ks))
	for _, k := range ks {
		out[k.key] = k.e
	}
	data, err := json.Marshal(out)
	if err != nil {
		return
	}
	path := claudeAffinityPath()
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	path, err = edit.Target(path) // a symlink stays, its target written
	if err != nil {
		return
	}
	// a name of this process's own: the magpie handing over writes this file
	// beside this one, and one temp path would have each take the other's
	tmp := path + ".magpie-tmp-" + strconv.Itoa(os.Getpid())
	if os.WriteFile(tmp, data, 0o600) != nil {
		return
	}
	if steady.Rename(tmp, path) != nil {
		os.Remove(tmp)
		return
	}
	if fi, err := os.Stat(path); err == nil {
		claudeAffinity.Lock()
		// what this magpie wrote isn't read back as another's
		claudeAffinity.from, claudeAffinity.mod = claudeAffinityPath(), fi.ModTime()
		claudeAffinity.Unlock()
	}
}
