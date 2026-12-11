package claudectr

import (
	"slices"
	"strings"
	"testing"
)

// The image makes the locales the containers name in LANG and LC_*
// (T-355): en_US.UTF-8 always, each other one once, in glibc's spelling,
// whether set in defaults or in one account; C and POSIX need none, and a
// locale that isn't UTF-8 is refused, naming where it is.
func TestConfigLocales(t *testing.T) {
	c := Config{
		Defaults: Spec{Env: map[string]string{"TZ": "Europe/Berlin"}},
		Accounts: map[string]Spec{
			"a@x.io": {Env: map[string]string{"LANG": "de_DE.UTF-8"}},
			"b@x.io": {Env: map[string]string{"LANG": "ja_JP.utf8", "LC_TIME": "de_DE.UTF-8"}},
			"c@x.io": {Env: map[string]string{"LANG": "C.UTF-8"}},
			"d@x.io": {Env: map[string]string{"LANG": "ca_ES.UTF-8@valencia"}},
			"e@x.io": {},
		},
	}
	got, err := c.Locales()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"ca_ES.UTF-8@valencia", "de_DE.UTF-8", "en_US.UTF-8", "ja_JP.UTF-8"}
	if !slices.Equal(got, want) {
		t.Fatalf("locales %q, want %q", got, want)
	}
	if got, _ := (Config{}).Locales(); !slices.Equal(got, []string{"en_US.UTF-8"}) {
		t.Fatalf("an empty file's locales %q", got)
	}
	for _, bad := range []string{"de_DE", "de_DE.ISO-8859-1", "German", "de_DE.UTF-8; rm -rf /"} {
		c := Config{Accounts: map[string]Spec{"a@x.io": {Env: map[string]string{"LANG": bad}}}}
		_, err := c.Locales()
		if err == nil || !strings.Contains(err.Error(), "a@x.io") {
			t.Errorf("LANG %q: %v, want an error naming the account", bad, err)
		}
	}
}

// The default image's tag follows the locales: a file naming only
// en_US.UTF-8 keeps the tag the Dockerfile alone gives (DefaultImage), and
// one naming another locale is another image, so a container is made
// again from an image that has it rather than run in C.
func TestDefaultImageFollowsTheLocales(t *testing.T) {
	plain := Config{Defaults: Spec{Env: map[string]string{"LANG": "en_US.UTF-8"}}}
	if plain.DefaultImage() != DefaultImage() {
		t.Fatalf("en_US alone: %s, want %s", plain.DefaultImage(), DefaultImage())
	}
	de := Config{Accounts: map[string]Spec{"a@x.io": {Env: map[string]string{"LANG": "de_DE.UTF-8"}}}}
	ja := Config{Accounts: map[string]Spec{"a@x.io": {Env: map[string]string{"LANG": "ja_JP.UTF-8"}}}}
	if de.DefaultImage() == DefaultImage() || de.DefaultImage() == ja.DefaultImage() {
		t.Fatalf("tags don't follow the locales: base %s, de %s, ja %s", DefaultImage(), de.DefaultImage(), ja.DefaultImage())
	}
	// the same locales, in another account or spelling, are the same image
	de2 := Config{Defaults: Spec{Env: map[string]string{"LANG": "de_DE.utf8"}}}
	if de.DefaultImage() != de2.DefaultImage() {
		t.Fatalf("one locale, two tags: %s and %s", de.DefaultImage(), de2.DefaultImage())
	}
	// a container's target is made from the file's image
	if p := de.policy(); p.image != de.DefaultImage() {
		t.Fatalf("the guard's image %s, want %s", p.image, de.DefaultImage())
	}
}
