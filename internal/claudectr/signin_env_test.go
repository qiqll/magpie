//go:build unix

package claudectr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A sign-in's own settings (the time zone and language the page names for
// a new account) are its container's, as accounts.<email> would give the
// account's: the image's locales are named with them, so both run in the
// same image and language.
func TestCtrNewSignInTakesItsOwnEnv(t *testing.T) {
	ctrDocker(t)
	ctrToolsHere(t, "1.2.3")
	c := Config{Enabled: true, SignIn: "container", Defaults: Spec{Env: map[string]string{"TZ": "UTC", "LANG": "en_US.UTF-8"}}}
	l, err := NewSignIn(c, Spec{Env: map[string]string{"TZ": "Asia/Tokyo", "LANG": "ja_JP.UTF-8"}})
	if err != nil || l == nil {
		t.Fatalf("%v %v", l, err)
	}
	if l.Spec.Env["TZ"] != "Asia/Tokyo" || l.Spec.Env["LANG"] != "ja_JP.UTF-8" || l.Spec.Env["SHELL"] != "/bin/bash" {
		t.Fatalf("env %v", l.Spec.Env)
	}
	if want := imageFor([]string{"en_US.UTF-8", "ja_JP.UTF-8"}); l.Image != want {
		t.Fatalf("image %q, want %q", l.Image, want)
	}
	plain, err := NewSignIn(c, Spec{})
	if err != nil || plain.Image != c.DefaultImage() || plain.Spec.Env["TZ"] != "UTC" {
		t.Fatalf("no settings of its own: %v %v %q", plain, err, plain.Image)
	}
	if _, err := NewSignIn(c, Spec{Env: map[string]string{"LANG": "Japanese"}}); err == nil || !strings.Contains(err.Error(), "not a UTF-8 locale") {
		t.Fatalf("a language that is no locale: %v", err)
	}
	if _, err := NewSignIn(c, Spec{Env: map[string]string{"API_KEY": "x"}}); err == nil || !strings.Contains(err.Error(), "secret") {
		t.Fatalf("a secret-looking variable: %v", err)
	}
}

// A language the image was not made with (one the sign-in named, so a
// locale of its own) stops the sign-in saying to build the image, not
// running in C.
func TestCtrSignInRefusesAnImageNotBuilt(t *testing.T) {
	dir := ctrDocker(t)
	ctrToolsHere(t, "1.2.3")
	l, err := NewSignIn(Config{Enabled: true, SignIn: "container"}, Spec{Env: map[string]string{"LANG": "ja_JP.UTF-8"}})
	if err != nil || l == nil {
		t.Fatalf("%v %v", l, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "noimage"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := l.Prepare(t.Context()); err == nil || !strings.Contains(err.Error(), "isn't built") || !strings.Contains(err.Error(), "image build") {
		t.Fatalf("no image: %v", err)
	}
}

// SignInDefaults is what the sign-in page shows: defaults' time zone and
// language (the host's zone and en_US.UTF-8 where the file names none).
func TestCtrSignInDefaults(t *testing.T) {
	tz, lang := SignInDefaults(Config{Defaults: Spec{Env: map[string]string{"TZ": "Asia/Tokyo", "LANG": "de_DE.UTF-8"}}})
	if tz != "Asia/Tokyo" || lang != "de_DE.UTF-8" {
		t.Fatalf("defaults %q %q", tz, lang)
	}
	tz, lang = SignInDefaults(Config{})
	if lang != baseLocale || tz != hostZone() {
		t.Fatalf("unset %q %q, want host %q", tz, lang, hostZone())
	}
}
