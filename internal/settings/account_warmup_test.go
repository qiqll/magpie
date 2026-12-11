package settings

import (
	"testing"
	"time"
)

// How long a new account warms up (Settings.NewAccountWarmupHours, T-354):
// 1 hour to 30 days, or none. Unset, 0 or less (a file edited by hand) is
// none; past the most reads as the most.
func TestNewAccountWarmup(t *testing.T) {
	for _, c := range []struct {
		hours *int
		want  time.Duration
	}{
		{nil, 0},
		{new(0), 0},
		{new(-3), 0},
		{new(24), 24 * time.Hour},
		{new(NewAccountWarmupMost + 100), NewAccountWarmupMost * time.Hour},
	} {
		if got := (Settings{NewAccountWarmupHours: c.hours}).NewAccountWarmup(); got != c.want {
			t.Errorf("%v: %v, want %v", c.hours, got, c.want)
		}
	}
}
