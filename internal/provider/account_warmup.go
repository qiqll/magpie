package provider

import (
	"time"

	"github.com/yetone/magpie/internal/settings"
)

// AccountWarmup is how long a new subscription account warms up
// (settings.NewAccountWarmupHours, T-354), 0 for none, as by default.
func AccountWarmup() time.Duration { return settings.Shared().NewAccountWarmup() }

// AccountWarming says whether the account user of the subscription id is
// still warming up at now: its vendor first served it through the gateway
// (AccountFirstUsed) less than warmup ago, or never yet. While it warms,
// the gateway doesn't give it a conversation that already carries a long
// history (gateway warmupAside): an account whose first request is a
// conversation hundreds of messages long is what an account passed between
// people looks like (需求方 2026-12-11, an account banned an hour after its
// first use, its first requests 90K to 360K tokens of conversations begun
// elsewhere). An account added before magpie kept AccountAdded, whose age
// isn't known, has warmed; so has one the ledger wasn't read for yet
// (FirstUsedRead) and was added longer ago than warmup. An account the
// gateway doesn't serve (gatewayServed) counts from AccountAdded, as
// growth's countIn does. providers.json is read once.
func AccountWarming(id, user string, now time.Time, warmup time.Duration) bool {
	if warmup <= 0 {
		return false
	}
	f := storedFile()
	s, ok := picksIn(f, id)
	if !ok {
		return false
	}
	k := accountKey(user)
	added := s.AccountAdded[k]
	if !gatewayServed(s) {
		// its agent asks its vendor itself, so its first use is never seen:
		// its days count from AccountAdded, as countIn counts them
		return addedKnown(added) && now.Sub(added) < warmup
	}
	if used := s.AccountFirstUsed[k]; addedKnown(used) {
		return now.Sub(used) < warmup
	}
	if !addedKnown(added) {
		return false
	}
	if f.FirstUsedRead {
		return true // added, its first request still to come
	}
	return now.Sub(added) < warmup
}
