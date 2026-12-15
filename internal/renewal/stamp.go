package renewal

// A renewal the user recorded (T-363, 需求方 2026-12-15): what became of a
// paid period — renewed, not renewed yet, or expired — and when. The
// period worked out from the opening date (Of) says when the vendor's 30
// days end and asks for a renewal; this says what the user found out
// about it, which the dates alone can't tell (a period paid again, a
// payment not made, an account the vendor has ended). It is kept beside
// the opening: an account's in providers.json, an IP's in ips.json.

import (
	"errors"
	"time"
)

// How a renewal may be said.
const (
	Renewed   = "renewed"   // paid again
	Unrenewed = "unrenewed" // not paid yet
	Expired   = "expired"   // over
)

// Renewal is a renewal as the user recorded it: State one of the words
// above ("" for none), and At when it was renewed (zero for none).
type Renewal struct {
	State string    `json:"state,omitempty"`
	At    time.Time `json:"at,omitzero"`
}

// IsZero reports whether nothing is recorded.
func (r Renewal) IsZero() bool { return r.State == "" && r.At.IsZero() }

// renewalAheadYears is how far a renewal time may be set ahead of now: a
// period paid a year or more on belongs to the user, a mistyped year
// doesn't.
const renewalAheadYears = 10

var (
	errRenewalState = errors.New("a renewal is renewed, unrenewed, expired, or not said")
	errRenewalAt    = errors.New("a renewal time is from 2000 on and at most 10 years ahead")
)

// CheckRenewal says whether r can be kept as a renewal the user recorded,
// nil when it can: a state magpie knows, and a time from 2000 on and at
// most renewalAheadYears ahead, so a mistyped year is refused rather than
// kept for good.
func CheckRenewal(r Renewal, now time.Time) error {
	switch r.State {
	case "", Renewed, Unrenewed, Expired:
	default:
		return errRenewalState
	}
	if r.At.IsZero() {
		return nil
	}
	if r.At.Year() < 2000 || r.At.After(now.AddDate(renewalAheadYears, 0, 0)) {
		return errRenewalAt
	}
	return nil
}

// NormalRenewal is r as it is kept: its state, and its time in UTC to the
// second; nothing recorded for none.
func NormalRenewal(r Renewal) Renewal {
	if r.State == "" && r.At.IsZero() {
		return Renewal{}
	}
	if !r.At.IsZero() {
		r.At = r.At.UTC().Truncate(time.Second)
	}
	return r
}
