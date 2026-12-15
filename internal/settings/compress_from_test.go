package settings

import "testing"

// The threshold a conversation that began elsewhere is compressed from
// (CompressFrom, T-359): the user's own number of tokens, 100K when it is
// unset, and 100K too for 0 or less (a file edited by hand). Any whole
// number above 0 is taken as it is: a higher one compresses less, a lower
// one more.
func TestCompressFrom(t *testing.T) {
	if DefaultCompressFrom != 100_000 {
		t.Fatalf("the default is %d, not 100K", DefaultCompressFrom)
	}
	for _, c := range []struct {
		from *int
		want int
	}{
		{nil, DefaultCompressFrom},
		{new(0), DefaultCompressFrom},
		{new(-20), DefaultCompressFrom},
		{new(1), 1},
		{new(50_000), 50_000},
		{new(60_000), 60_000},
		{new(150_000), 150_000},
		{new(10_000_000), 10_000_000},
	} {
		if got := (Settings{CompressFrom: c.from}).CompressFromTokens(); got != c.want {
			t.Errorf("%v: %d tokens, want %d", c.from, got, c.want)
		}
	}
}
