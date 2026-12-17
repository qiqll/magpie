package settings

// The growth policy (T-078): a subscription account added to magpie
// lately is used to a share of its windows that grows with the days since
// it was added, so a new account isn't run hard from its first day. A
// stage starts on a day (From) and holds one window (5 hours, or the week)
// at a share; stages that start on the same day are one stage. Each window
// of an account is held at the share of the latest stage its days have
// reached that lists that window: a window a later stage leaves out keeps
// the share it had (T-128; until then only the latest stage's windows were
// held, and the others let go). provider.CapsOf reads it.

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/lazyre"
)

// The windows a growth stage holds: the 5 hours, and the week (each of a
// vendor's 7-day windows, per model too).
const (
	GrowthFiveHours = "5h"
	GrowthWeek      = "7d"
)

// GrowthWindows are the windows a stage can hold.
var GrowthWindows = []string{GrowthFiveHours, GrowthWeek}

// GrowthDaysMost is the latest day a stage can start on.
const GrowthDaysMost = 365

// GrowthSessionsMost is the most conversations a policy can hold one
// account to at once (GrowthPolicy.Sessions). A cap this high is no cap:
// no account is on that many conversations at once.
const GrowthSessionsMost = 100

// GrowthStage holds Window of an account at Cap percent (1–99) from day
// From after the account was added, until the next stage that holds the
// same window starts.
type GrowthStage struct {
	From   int    `json:"from"`
	Window string `json:"window"`
	Cap    int    `json:"cap"`
}

// GrowthStagesBefore are the stages a user who set none was held by
// before policies were kept (T-129; Standard since, 需求方 2026-11-10):
// the 5 hours at 50% to day 7, at 90% to day 14 and at 95% after; the week
// at 80% from day 3 on.
func GrowthStagesBefore() []GrowthStage {
	return []GrowthStage{
		{From: 0, Window: GrowthFiveHours, Cap: 50},
		{From: 3, Window: GrowthWeek, Cap: 80},
		{From: 7, Window: GrowthFiveHours, Cap: 90},
		{From: 14, Window: GrowthFiveHours, Cap: 95},
	}
}

// GrowthError is a growth policy, or a save of the policies, refused
// (T-139): Code says which rule (one of GrowthCodes), Vals the values its
// words name, so a page says it in its own language; Error is the
// English, as it always was. Err is what it wraps, if anything.
type GrowthError struct {
	Code string
	Vals map[string]string
	Msg  string
	Err  error
}

func (e *GrowthError) Error() string { return e.Msg }
func (e *GrowthError) Unwrap() error { return e.Err }

// GrowthUnreadable is EditGrowth refused because settings.json can't be
// read: what it holds is unknown, so nothing is saved.
const GrowthUnreadable = "unreadable"

// GrowthCodes are the codes a GrowthError of this package has, each said
// in the page's words by Settings › Growth policy (growthWhy).
var GrowthCodes = []string{
	"stage_day", "stage_window", "stage_cap", "stage_twice",
	"builtin", "id", "id_twice", "name_needed", "name_long", "name_twice",
	"default_gone", "count_days", "ramp_start", "ramp_days", "kind",
	"sessions",
	GrowthUnreadable,
}

type vals = map[string]string

func growthRefused(code string, v vals, format string, args ...any) error {
	return &GrowthError{Code: code, Vals: v, Msg: fmt.Sprintf(format, args...)}
}

// CheckGrowth says what is wrong with a policy, nil when nothing is: each
// stage starts on a day from 0 to GrowthDaysMost, holds one of
// GrowthWindows at 1–99%, and no two hold the same window from one day.
func CheckGrowth(stages []GrowthStage) error {
	seen := map[GrowthStage]bool{}
	for _, g := range stages {
		if g.From < 0 || g.From > GrowthDaysMost {
			return growthRefused("stage_day", vals{"got": strconv.Itoa(g.From)}, "a growth stage starts on a day from 0 to %d, not %d", GrowthDaysMost, g.From)
		}
		if !slices.Contains(GrowthWindows, g.Window) {
			return growthRefused("stage_window", vals{"got": g.Window}, "a growth stage holds the %q or %q window, not %q", GrowthFiveHours, GrowthWeek, g.Window)
		}
		if g.Cap < 1 || g.Cap > 99 {
			return growthRefused("stage_cap", vals{"got": strconv.Itoa(g.Cap)}, "a growth stage holds its window at 1%% to 99%%, not %d%%", g.Cap)
		}
		k := GrowthStage{From: g.From, Window: g.Window}
		if seen[k] {
			return growthRefused("stage_twice", vals{"window": g.Window, "day": strconv.Itoa(g.From)}, "two growth stages hold the %s window from day %d", g.Window, g.From)
		}
		seen[k] = true
	}
	return nil
}

// The growth policies (T-129): the user keeps policies of their own
// (GrowthPolicies) beside magpie's built-in ones (BuiltinGrowth), and one
// of them is the default (GrowthDefault), the one every account is held
// by. A policy ramps (GrowthRamp): each window of an account is held at
// Start% on its day 0, rising day by day to 100% on day Days, the 5 hours
// and the week alike; or it is stages (GrowthStaged), read as Growth's
// stages always were (growthCaps, T-128); or it holds nothing
// (GrowthOff). A user who set nothing is held by GrowthStandard (需求方
// 2026-11-10); one who set stages of their own before policies were kept
// (Growth) has them as a stages policy of their own, the default
// (MigrateGrowth), so they are held day by day as before.

// The kinds of growth policy.
const (
	GrowthRamp   = "ramp"
	GrowthStaged = "stages"
	GrowthOff    = "off"
)

// The built-in policies' ids, which no policy of the user's takes.
const (
	GrowthStandard = "standard"
	GrowthGentle   = "gentle"
	GrowthCautious = "cautious"
	GrowthNone     = "off"
)

// GrowthMine is the id the stages a user set before policies were kept
// are moved to (MigrateGrowth), and that Settings › Growth policy's
// stages are saved to while its page edits stages alone.
const GrowthMine = "mine"

// GrowthNameMost is the longest a policy's id or name is, in characters.
const GrowthNameMost = 64

// How a policy counts an account's days (GrowthPolicy.CountDays, T-134):
// "" the calendar's, every 24 hours since its first use; GrowthUsedDays
// only the days the gateway served a request of it, so an idle account
// doesn't move on. Magpie's own ramps count the days used (需求方
// 2026-11-11), and so does a policy the user makes from then on; one of
// theirs saved before, with no countDays, keeps the calendar's.
const GrowthUsedDays = "used"

// GrowthPolicy is a growth policy: a ramp from Start% on day 0 to 100% on
// day Days, or stages, or none. CountDays is how its days are counted: ""
// (calendar days, every policy of the user's saved before T-134) or
// GrowthUsedDays (every built-in ramp's). Sessions is the most
// conversations of each account the policy holds at once (T-335): a new
// one goes to another account of the user's while it is reached, and is
// taken by it again, as no cap had it, when every account is there. nil
// is no cap, as every policy kept before T-335 and magpie's own have.
// SessionsByPlan is the same cap for the accounts of a plan type (T-366),
// keyed by PlanKey: an account of a plan named here is held to its number,
// and one of a plan it doesn't name to Sessions, as every account was
// before. Builtin is set on magpie's own, which are never saved and can't
// be changed or removed.
type GrowthPolicy struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Kind           string         `json:"kind"`
	Start          int            `json:"start,omitempty"`
	Days           int            `json:"days,omitempty"`
	Stages         []GrowthStage  `json:"stages,omitempty"`
	CountDays      string         `json:"countDays,omitempty"`
	Sessions       *int           `json:"sessions,omitempty"`
	SessionsByPlan map[string]int `json:"sessionsByPlan,omitempty"`
	Builtin        bool           `json:"builtin,omitempty"`
}

// SessionsCap is the most conversations of each account p holds at once
// (Sessions), 0 for no cap.
func (p GrowthPolicy) SessionsCap() int {
	if p.Sessions == nil {
		return 0
	}
	return *p.Sessions
}

// planCapKey is SessionsByPlan's key for provider and plan (T-377): the
// provider id in lower case, "/", and the plan's PlanKey; a key with no
// provider ("pro") is the one written before T-377 and holds for every
// provider. Provider ids hold no "/", so the first one splits the two.
func planCapKey(provider, plan string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	k := PlanKey(plan)
	if p == "" || k == "" {
		return k
	}
	return p + "/" + k
}

// planCapParts is key as SessionsByPlan holds it, split into provider
// (lower case, "" for a key written before T-377) and plan (PlanKey).
func planCapParts(key string) (provider, plan string) {
	if p, pl, ok := strings.Cut(key, "/"); ok {
		return strings.ToLower(strings.TrimSpace(p)), PlanKey(pl)
	}
	return "", PlanKey(key)
}

// SessionsFor is the most conversations of each account of provider's
// plan type plan the policy holds at once: its SessionsByPlan for that
// provider and plan (T-377), else one written for the plan alone (the
// spelling before T-377, which holds for every provider), else its
// Sessions (T-366), 0 for no cap. A plan type is compared as PlanKey has
// it, so "Pro" is named by "pro" too. An account whose plan is unknown
// ("") follows Sessions, as every account did before. A plan's number
// outside 1 to GrowthSessionsMost (a settings.json written by hand, which
// is read and never refused) is no number of its own: the account follows
// Sessions, never no cap. The gateway asks it on every start, so a map
// kept as EditGrowth keeps it (by PlanKey) is read with one lookup.
func (p GrowthPolicy) SessionsFor(provider, plan string) int {
	if k := PlanKey(plan); k != "" && len(p.SessionsByPlan) > 0 {
		if n, ok := p.sessionCapFor(provider, k); ok && n >= 1 && n <= GrowthSessionsMost {
			return n
		}
		// a policy saved before T-377 names no provider: its plan alone
		// holds for every provider
		if n, ok := p.sessionCapFor("", k); ok && n >= 1 && n <= GrowthSessionsMost {
			return n
		}
	}
	return p.SessionsCap()
}

// sessionCapFor is the number SessionsByPlan holds for provider ("" for
// a key with no provider) and plan k (PlanKey), ok false for none. A key
// not kept in that spelling (written by hand in another case) is read
// the same, the least of its spellings' keys, so two of them read the same
// on every request.
func (p GrowthPolicy) sessionCapFor(provider, k string) (int, bool) {
	want := planCapKey(provider, k)
	best, least := 0, ""
	ok := false
	for named, v := range p.SessionsByPlan {
		pr, pl := planCapParts(named)
		if planCapKey(pr, pl) != want {
			continue
		}
		if !ok || named < least {
			least, best, ok = named, v, true
		}
	}
	return best, ok
}

// HoldsSessions is whether the policy holds some account to a number of
// conversations at once: its Sessions, or a plan's own.
func (p GrowthPolicy) HoldsSessions() bool {
	if p.SessionsCap() > 0 {
		return true
	}
	for _, n := range p.SessionsByPlan {
		if n > 0 {
			return true
		}
	}
	return false
}

// BuiltinGrowth are magpie's own policies, read only: Standard (50% to
// 100% in 14 days), Gentle (70% in 7), Cautious (30% in 30), each counting
// the days used (until 2026-11-11 the calendar's), and Off.
func BuiltinGrowth() []GrowthPolicy {
	return []GrowthPolicy{
		builtinGrowth(GrowthStandard), builtinGrowth(GrowthGentle),
		builtinGrowth(GrowthCautious), builtinGrowth(GrowthNone),
	}
}

// builtinGrowth is the built-in policy id, or no policy (no ID). It
// makes nothing on the heap, as withGrowth asks on every request.
func builtinGrowth(id string) GrowthPolicy {
	switch id {
	case GrowthStandard:
		return GrowthPolicy{ID: id, Name: "Standard", Kind: GrowthRamp, Start: 50, Days: 14, CountDays: GrowthUsedDays, Builtin: true}
	case GrowthGentle:
		return GrowthPolicy{ID: id, Name: "Gentle", Kind: GrowthRamp, Start: 70, Days: 7, CountDays: GrowthUsedDays, Builtin: true}
	case GrowthCautious:
		return GrowthPolicy{ID: id, Name: "Cautious", Kind: GrowthRamp, Start: 30, Days: 30, CountDays: GrowthUsedDays, Builtin: true}
	case GrowthNone:
		return GrowthPolicy{ID: id, Name: "Off", Kind: GrowthOff, Builtin: true}
	}
	return GrowthPolicy{}
}

// GrowthInEffect is the policy accounts are held by: the one the user made
// the default (GrowthDefault), their own before a built-in of the same id
// a later magpie may add; their stages from before policies were kept
// (Growth) while they named none; Standard otherwise, and when the one
// named is gone. Its stages are read only: withGrowth asks it on every
// request, of Shared's settings. A settings.json holding what CheckGrowthPolicies
// refuses (a kind a later magpie wrote, a default gone) is read, never
// refused: Save doesn't check the policies, so it never blocks another
// setting's save or a restore; EditGrowth does.
func (s Settings) GrowthInEffect() GrowthPolicy {
	if s.GrowthDefault == "" && s.Growth != nil {
		// stages from before policies were kept, as MigrateGrowth makes
		// them the default
		id, name := migratedID(s.GrowthPolicies)
		return GrowthPolicy{ID: id, Name: name, Kind: GrowthStaged, Stages: *s.Growth}
	}
	if s.GrowthDefault != "" {
		for _, p := range s.GrowthPolicies {
			if p.ID == s.GrowthDefault {
				return p
			}
		}
		if p := builtinGrowth(s.GrowthDefault); p.ID != "" {
			return p
		}
	}
	return builtinGrowth(GrowthStandard)
}

// GrowthOf is the policy a subscription that picked id is held by (T-131):
// the user's own of that id, before a built-in one a later magpie may
// add; the built-in one; the default (GrowthInEffect) for "" (follow the
// default) and for an id no policy has, one deleted since it was picked or
// written by another magpie. withGrowth asks it on every request: it makes
// nothing on the heap.
func (s Settings) GrowthOf(id string) GrowthPolicy {
	if p, ok := s.growthPicked(id); ok {
		return p
	}
	if s.Growth != nil && id != "" {
		// the stages from before policies were kept, picked as
		// GrowthPoliciesAll lists them before MigrateGrowth has run
		if st := s.stagesToMove(); st != nil {
			if mine, name := migratedID(s.GrowthPolicies); id == mine {
				return GrowthPolicy{ID: mine, Name: name, Kind: GrowthStaged, Stages: *st}
			}
		}
	}
	return s.GrowthInEffect()
}

// GrowthFor is the policy an account that picked account, of a
// subscription that picked sub, is held by (T-133): the account's own pick
// first, while a policy has it; else the subscription's, as GrowthOf reads
// it (the default for none, or for one no policy has). An account's pick
// that is gone falls to its subscription's, not to the default. Asked on
// every request as GrowthOf is: nothing on the heap.
func (s Settings) GrowthFor(account, sub string) GrowthPolicy {
	if account != "" && s.GrowthKnows(account) {
		return s.GrowthOf(account)
	}
	return s.GrowthOf(sub)
}

// GrowthKnows says a policy has the id, so a subscription can pick it: a
// built-in one, the user's own, or their stages from before policies were
// kept (as GrowthPoliciesAll lists them).
func (s Settings) GrowthKnows(id string) bool {
	if _, ok := s.growthPicked(id); ok {
		return true
	}
	if s.stagesToMove() != nil {
		mine, _ := migratedID(s.GrowthPolicies)
		return id == mine
	}
	return false
}

func (s Settings) growthPicked(id string) (GrowthPolicy, bool) {
	if id == "" {
		return GrowthPolicy{}, false
	}
	for _, p := range s.GrowthPolicies {
		if p.ID == id {
			return p, true
		}
	}
	if p := builtinGrowth(id); p.ID != "" {
		return p, true
	}
	return GrowthPolicy{}, false
}

// GrowthPoliciesAll are the built-in policies, then the user's own, as
// MigrateGrowth would keep them. The list is the caller's own.
func (s Settings) GrowthPoliciesAll() []GrowthPolicy {
	m := s
	m.GrowthPolicies = slices.Clone(s.GrowthPolicies)
	MigrateGrowth(&m)
	out := BuiltinGrowth()
	for _, p := range m.GrowthPolicies {
		p.Stages = slices.Clone(p.Stages)
		p.Sessions = cloneInt(p.Sessions)
		p.SessionsByPlan = cloneSessionsByPlan(p.SessionsByPlan)
		out = append(out, p)
	}
	return out
}

// cloneSessionsByPlan is a copy of m, nil for nil.
func cloneSessionsByPlan(m map[string]int) map[string]int {
	if m == nil {
		return nil
	}
	out := make(map[string]int, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// cloneInt is a copy of n, nil for nil.
func cloneInt(n *int) *int {
	if n == nil {
		return nil
	}
	v := *n
	return &v
}

// migratedName is the name the stages from before policies were kept are
// given; the user can rename it.
const migratedName = "My policy (migrated)"

func migratedGrowth(stages []GrowthStage, id, name string) GrowthPolicy {
	st := slices.Clone(stages)
	if st == nil {
		st = []GrowthStage{} // none on purpose: holds nothing, as before
	}
	return GrowthPolicy{ID: id, Name: name, Kind: GrowthStaged, Stages: st}
}

// MigrateGrowth moves the stages s set before policies were kept (Growth)
// to a stages policy of the user's own, which becomes the default unless
// another is already: each account is held day by day as it was. Growth
// is cleared, a mirror too (stagesToMove), which moves nothing. false when there was nothing to move. s.GrowthPolicies is
// appended to: a caller holding a shared list clones it first.
func MigrateGrowth(s *Settings) bool {
	st := s.stagesToMove()
	if st == nil {
		s.Growth = nil
		return false
	}
	id, name := migratedID(s.GrowthPolicies)
	s.GrowthPolicies = append(s.GrowthPolicies, migratedGrowth(*st, id, name))
	if s.GrowthDefault == "" {
		s.GrowthDefault = id
	}
	s.Growth = nil
	return true
}

// GrowthMirror is the stages a save keeps in Growth beside the policies
// (T-138), for a magpie from before policies were kept, which reads Growth
// alone and writes back only what it reads: synced to such a magpie, or
// run by it on the same settings.json, the user's stages would be lost
// both ways (it holds by its old default stages, and its next save drops
// growthPolicies and growthDefault). They are the default's when it is a
// stages policy of the user's that counts calendar days, as the one
// migrated is, so that magpie holds every account day by day as this one
// does; none (every save clears Growth) for any other default, which that
// magpie can't read, so it holds by its old default stages. Stages
// CheckGrowth refuses are never mirrored, so Save doesn't refuse what it
// didn't check. Asked by a save only. This magpie reads the policies,
// never the mirror (stagesToMove).
func (s Settings) GrowthMirror() ([]GrowthStage, bool) {
	if s.GrowthDefault == "" {
		return nil, false
	}
	for _, p := range s.GrowthPolicies {
		if p.ID == s.GrowthDefault {
			if p.Kind == GrowthStaged && p.CountDays == "" && CheckGrowth(p.Stages) == nil {
				return p.Stages, true
			}
			return nil, false
		}
	}
	return nil, false
}

// stagesToMove is Growth while it holds stages from before policies were
// kept, nil when it is none or a mirror: beside a default, the stages of
// a stages policy of the user's that counts calendar days, as a save
// mirrors them (GrowthMirror). That is the default's, or the one that was
// the default when another magpie wrote the file (a default changed by
// hand, or one gone, or stages a later magpie checks and this one
// doesn't): what the policies hold already, never moved again as a
// second policy, and written again or cleared by the next save. It makes
// nothing on the heap: GrowthOf asks it on every request.
func (s Settings) stagesToMove() *[]GrowthStage {
	if s.Growth == nil {
		return nil
	}
	if s.GrowthDefault != "" {
		for _, p := range s.GrowthPolicies {
			if p.Kind == GrowthStaged && p.CountDays == "" && slices.Equal(p.Stages, *s.Growth) {
				return nil
			}
		}
	}
	return s.Growth
}

// migratedID is the id and name the stages from before policies were
// kept are moved to: GrowthMine and migratedName, or the first of
// "mine-2", "mine-3"… (and "… 2") no policy of own or magpie's has.
func migratedID(own []GrowthPolicy) (string, string) {
	if !growthTaken(own, GrowthMine, migratedName) {
		return GrowthMine, migratedName // made nothing on the heap
	}
	for n := 2; ; n++ {
		id, name := fmt.Sprintf("%s-%d", GrowthMine, n), fmt.Sprintf("%s %d", migratedName, n)
		if !growthTaken(own, id, name) {
			return id, name
		}
	}
}

// growthTaken says a policy of own, or a built-in one, has the id or the
// name (in any case).
func growthTaken(own []GrowthPolicy, id, name string) bool {
	if builtinGrowth(id).ID != "" {
		return true
	}
	for _, p := range own {
		if p.ID == id || strings.EqualFold(strings.TrimSpace(p.Name), name) {
			return true
		}
	}
	return false
}

// growthIDChars are the characters a policy's id is made of.
var growthIDChars = lazyre.New(`^[A-Za-z0-9_-]+$`)

// CheckGrowthPolicies says what is wrong with the user's own policies and
// the default named (a *GrowthError), nil when nothing is: each has an id of letters,
// digits, - and _ no built-in one has, and a name, neither longer than
// GrowthNameMost nor had by another policy (a name in any case); a ramp
// starts at 1–99% and reaches 100% in 1–GrowthDaysMost days; stages pass
// CheckGrowth; none is built in. The default is "" or a policy's id.
func CheckGrowthPolicies(own []GrowthPolicy, def string) error {
	ids := map[string]bool{}
	names := map[string]bool{}
	for _, b := range BuiltinGrowth() {
		ids[b.ID] = true
		names[strings.ToLower(b.Name)] = true
	}
	for _, p := range own {
		if builtinGrowth(p.ID).ID != "" {
			return growthRefused("builtin", vals{"id": p.ID}, "the built-in growth policy %q can't be changed", p.ID)
		}
		if !growthIDChars.MatchString(p.ID) || utf8.RuneCountInString(p.ID) > GrowthNameMost {
			return growthRefused("id", vals{"got": p.ID}, "a growth policy's id is up to %d letters, digits, - and _, not %q", GrowthNameMost, p.ID)
		}
		if ids[p.ID] {
			return growthRefused("id_twice", vals{"id": p.ID}, "two growth policies have the id %q", p.ID)
		}
		ids[p.ID] = true
		name := strings.TrimSpace(p.Name)
		if name == "" {
			return growthRefused("name_needed", vals{"id": p.ID}, "the growth policy %q needs a name", p.ID)
		}
		if utf8.RuneCountInString(name) > GrowthNameMost {
			return growthRefused("name_long", nil, "a growth policy's name is up to %d characters", GrowthNameMost)
		}
		if names[strings.ToLower(name)] {
			return growthRefused("name_twice", vals{"name": name}, "two growth policies are named %q", name)
		}
		names[strings.ToLower(name)] = true
		if err := CheckGrowthShape(p); err != nil {
			return err
		}
	}
	if def != "" && !ids[def] {
		return growthRefused("default_gone", vals{"id": def}, "no growth policy has the id %q", def)
	}
	return nil
}

// CheckGrowthShape says what is wrong with how p holds an account, nil
// when nothing is: a ramp starts at 1–99% and reaches 100% in
// 1–GrowthDaysMost days, and stages pass CheckGrowth; its days are counted
// on the calendar ("") or by use (GrowthUsedDays); its Sessions (T-335)
// are none (no cap) or 1–GrowthSessionsMost, and its SessionsByPlan (T-366)
// likewise, each plan type named once. A user's policy is one
// or the other; Off is magpie's alone.
func CheckGrowthShape(p GrowthPolicy) error {
	if p.CountDays != "" && p.CountDays != GrowthUsedDays {
		return growthRefused("count_days", vals{"got": p.CountDays}, "a growth policy counts calendar days (\"\") or the days used (%q), not %q", GrowthUsedDays, p.CountDays)
	}
	if n := p.Sessions; n != nil && (*n < 1 || *n > GrowthSessionsMost) {
		return growthRefused("sessions", vals{"got": strconv.Itoa(*n)}, "a growth policy holds an account to 1 to %d conversations at once, not %d (leave it out for no cap)", GrowthSessionsMost, *n)
	}
	if err := checkSessionsByPlan(p.SessionsByPlan); err != nil {
		return err
	}
	switch p.Kind {
	case GrowthRamp:
		if p.Start < 1 || p.Start > 99 {
			return growthRefused("ramp_start", vals{"got": strconv.Itoa(p.Start)}, "a growth ramp starts at 1%% to 99%%, not %d%%", p.Start)
		}
		if p.Days < 1 || p.Days > GrowthDaysMost {
			return growthRefused("ramp_days", vals{"got": strconv.Itoa(p.Days)}, "a growth ramp reaches 100%% in 1 to %d days, not %d", GrowthDaysMost, p.Days)
		}
	case GrowthStaged:
		return CheckGrowth(p.Stages)
	default:
		return growthRefused("kind", vals{"got": p.Kind}, "a growth policy ramps (%q) or has stages (%q), not %q", GrowthRamp, GrowthStaged, p.Kind)
	}
	return nil
}

// checkSessionsByPlan says what is wrong with m, a policy's conversations
// at once by plan type (SessionsByPlan, T-366), nil when nothing is: each
// names a plan type (cleaned and up to ProviderPlanMost characters), no
// two spell one plan alike, and each is 1 to GrowthSessionsMost. 0 is
// refused: a save can't mean "no cap" by a number a typo makes.
func checkSessionsByPlan(m map[string]int) error {
	seen := map[string]string{}
	for key, n := range m {
		p, pl, scoped := strings.Cut(key, "/")
		if !scoped {
			p, pl = "", p
		}
		provider, plan := cleanPlanName(p), cleanPlanName(pl)
		if scoped && provider == "" {
			return growthRefused("sessions_plan_name", nil, "a plan type with its own limit needs a name")
		}
		if provider != "" && utf8.RuneCountInString(provider) > ProviderPlanMost {
			return growthRefused("sessions_plan_long", vals{"plan": provider}, "a provider id is up to %d characters, not %q", ProviderPlanMost, provider)
		}
		name := plan
		if scoped {
			name = provider + "/" + plan
		}
		if plan == "" {
			return growthRefused("sessions_plan_name", nil, "a plan type with its own limit needs a name")
		}
		if utf8.RuneCountInString(plan) > ProviderPlanMost {
			return growthRefused("sessions_plan_long", vals{"plan": name}, "a plan type is up to %d characters, not %q", ProviderPlanMost, name)
		}
		if k := planCapKey(provider, plan); seen[k] != "" {
			return growthRefused("sessions_plan_twice", vals{"plan": name, "first": seen[k]}, "the plan type %q has two limits, as %q and %q", name, seen[k], name)
		} else {
			seen[k] = name
		}
		if n < 1 || n > GrowthSessionsMost {
			return growthRefused("sessions_plan", vals{"plan": name, "got": strconv.Itoa(n)}, "an account of the plan type %q is held to 1 to %d conversations at once, not %d (leave it out to follow the policy's)", name, GrowthSessionsMost, n)
		}
	}
	return nil
}

// normalSessionsByPlan is m as it is kept (SessionsByPlan, T-366): a copy,
// each plan under its PlanKey, nil for none. What is wrong with one is
// CheckGrowthShape's to refuse, so nothing is dropped here (a value dropped
// would be a save that meant a cap and kept none): a map with a plan it
// can't key, or two spellings of one plan, is copied as it came, for the
// check to name.
func normalSessionsByPlan(m map[string]int) map[string]int {
	if m == nil {
		return nil
	}
	out := make(map[string]int, len(m))
	for key, n := range m {
		// a key with "/" and no provider ("/pro") is copied as it came, for
		// the check to refuse, never turned into the legacy plan alone
		if p, _, scoped := strings.Cut(key, "/"); scoped && strings.TrimSpace(p) == "" {
			return cloneSessionsByPlan(m)
		}
		provider, plan := planCapParts(key)
		k := planCapKey(provider, plan)
		if _, twice := out[k]; k == "" || twice {
			return cloneSessionsByPlan(m)
		}
		out[k] = n
	}
	return out
}

// NormalGrowthPolicies is own as it is kept: names trimmed, and each
// with only what its kind reads (a ramp no stages, stages no ramp), never
// marked built in. The list is new.
func NormalGrowthPolicies(own []GrowthPolicy) []GrowthPolicy {
	var out []GrowthPolicy
	for _, p := range own {
		p.Name, p.Builtin = strings.TrimSpace(p.Name), false
		p.Sessions = cloneInt(p.Sessions)
		p.SessionsByPlan = normalSessionsByPlan(p.SessionsByPlan)
		switch p.Kind {
		case GrowthRamp:
			p.Stages = nil
		case GrowthStaged:
			p.Start, p.Days = 0, 0
			p.Stages = slices.Clone(p.Stages)
			if p.Stages == nil {
				p.Stages = []GrowthStage{}
			}
		}
		out = append(out, p)
	}
	return out
}

// EditGrowth changes the user's own growth policies and the default alone,
// as edit returns them from what the file holds now, the stages from
// before policies were kept moved first (MigrateGrowth), under the
// settings file's lock. (A Settings page save carries the policies from
// the file as it read them before its own lock, as it carries every field
// it doesn't send.) A settings file that
// can't be read is left as it is, with the error: what it holds is
// unknown, never "no policies" (a *GrowthError, GrowthUnreadable). edit is given a copy; what it returns is
// kept as NormalGrowthPolicies has it once CheckGrowthPolicies passes, and
// an error from either saves nothing.
func EditGrowth(edit func(own []GrowthPolicy, def string) ([]GrowthPolicy, string, error)) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		// what went wrong, without the path the page names already
		cause := err.Error()
		if pe := (*fs.PathError)(nil); errors.As(err, &pe) {
			cause = pe.Err.Error()
		} else if u := errors.Unwrap(err); u != nil {
			cause = u.Error()
		}
		return &GrowthError{Code: GrowthUnreadable, Vals: map[string]string{"path": Path(), "cause": cause}, Msg: err.Error(), Err: err}
	}
	s.GrowthPolicies = slices.Clone(s.GrowthPolicies)
	MigrateGrowth(&s)
	own := NormalGrowthPolicies(s.GrowthPolicies)
	own, def, err := edit(own, s.GrowthDefault)
	if err != nil {
		return err
	}
	own = NormalGrowthPolicies(own)
	if err := CheckGrowthPolicies(own, def); err != nil {
		return err
	}
	s.GrowthPolicies, s.GrowthDefault = own, def
	return save(s, false)
}

// WithOwnStages is own and def with stages saved as the user's own stages
// policy, made the default: the default's, when it is a stages policy of
// the user's; GrowthMine's, when it has stages; a new one named as the
// migrated stages are (migratedID) otherwise, counting the days used as a
// new policy does (the one kept keeps how it counts). own is not written.
func WithOwnStages(own []GrowthPolicy, def string, stages []GrowthStage) ([]GrowthPolicy, string, error) {
	own = slices.Clone(own)
	at := slices.IndexFunc(own, func(p GrowthPolicy) bool { return p.ID == def && p.Kind == GrowthStaged })
	if at < 0 {
		at = slices.IndexFunc(own, func(p GrowthPolicy) bool { return p.ID == GrowthMine && p.Kind == GrowthStaged })
	}
	if at < 0 {
		id, name := migratedID(own)
		own = append(own, GrowthPolicy{ID: id, Name: name, Kind: GrowthStaged, CountDays: GrowthUsedDays})
		at = len(own) - 1
	}
	own[at].Stages = slices.Clone(stages)
	return own, own[at].ID, nil
}
