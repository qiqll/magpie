package claudectr

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/brand"
	"github.com/yetone/magpie/internal/lazyre"
)

//go:embed Dockerfile
var dockerfile []byte

// baseLocale is the locale every image makes: a container whose LANG
// names none is in it (builtin's).
const baseLocale = "en_US.UTF-8"

// localeName is a locale as LANG may spell it: language_TERRITORY, then
// UTF-8 in any case with or without its hyphen, a modifier, or both
// (de_DE.UTF-8, ca_ES@valencia, sr_RS.UTF-8@latin). One with no codeset is
// UTF-8 only where glibc's SUPPORTED says so (ca_ES@valencia is, de_DE@euro
// isn't), which the image's build checks.
var localeName = lazyre.New(`^([a-z]{2,3}_[A-Z]{2})(\.(?i:utf-?8))?(@[a-z]+)?$`)

// Locales are the UTF-8 locales c's containers name in LANG and LC_*,
// in Defaults and in each account over them, as they spell them with the
// codeset written UTF-8 (de_DE.utf8 is de_DE.UTF-8; ca_ES@valencia stays
// as it is), sorted, baseLocale always among them (T-355): the image makes
// them, so a container's LANG is what it says, not C. C, POSIX and C.UTF-8
// are glibc's own and made by none. One spelled as no locale is, or a
// bare name with no modifier (de_DE: ISO-8859-1), is an error naming
// where it is; accounts and variables are read in order, so the first
// such is the one named.
func (c Config) Locales() ([]string, error) { return c.localesWith(nil) }

// localesWith is Locales with over's, a sign-in's own settings (NewSignIn),
// when given: the account it signs in to isn't known yet, so what the page
// names for it is a locale of the image the same way.
func (c Config) localesWith(over *Spec) ([]string, error) {
	out := []string{baseLocale}
	add := func(where string, s Spec) error {
		for _, k := range slices.Sorted(maps.Keys(s.Env)) {
			v := s.Env[k]
			if k != "LANG" && !strings.HasPrefix(k, "LC_") {
				continue
			}
			l, ok := localeNameOf(v)
			if !ok {
				return fmt.Errorf("%s, %s: env %s %q is not a UTF-8 locale like de_DE.UTF-8", Path(), where, k, v)
			}
			if l == "" {
				continue
			}
			if !slices.Contains(out, l) {
				out = append(out, l)
			}
		}
		return nil
	}
	if err := add("defaults", builtin().over(c.Defaults)); err != nil {
		return nil, err
	}
	for _, email := range slices.Sorted(maps.Keys(c.Accounts)) {
		if err := add("account "+email, builtin().over(c.Defaults).over(c.Accounts[email])); err != nil {
			return nil, err
		}
	}
	if over != nil {
		if err := add("the sign-in", *over); err != nil {
			return nil, err
		}
	}
	slices.Sort(out)
	return out, nil
}

// localeNameOf is a LANG or LC_* value as the locale the image makes:
// "" for one glibc has as it is (C, POSIX, C.UTF-8), and ok false when
// it isn't a UTF-8 locale such a variable may name.
func localeNameOf(v string) (name string, ok bool) {
	switch v {
	case "", "C", "POSIX", "C.UTF-8", "C.utf8":
		return "", true
	}
	m := localeName.FindStringSubmatch(v)
	if m == nil || m[2] == "" && m[3] == "" {
		return "", false
	}
	if m[2] != "" {
		return m[1] + ".UTF-8" + m[3], true
	}
	return m[1] + m[3], true
}

// imageSum names the default image's tag: the Dockerfile and the locales
// it makes (T-355), so a changed Dockerfile, or a locale an account names
// that the image doesn't have, is a new image, and every container is
// made again from it.
func imageSum(locales []string) string {
	h := sha256.New()
	h.Write(dockerfile)
	if !slices.Equal(locales, []string{baseLocale}) {
		h.Write([]byte("\x00" + strings.Join(locales, " ")))
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// DefaultImage is the image `magpie claude-ctr image build` makes for c:
// its tag names the locales c's containers need (Locales), so one an
// account names after the image was built is asked to be built again
// (Ensure's "build the image with …") rather than run in C. A c whose
// locales are wrong names the base image here; NewTarget and NewSignIn
// refuse such a file (Locales' error) before any container is made.
func (c Config) DefaultImage() string {
	locales, err := c.Locales()
	if err != nil {
		locales = []string{baseLocale}
	}
	return imageFor(locales)
}

// imageFor is the image that makes locales (imageSum's tag).
func imageFor(locales []string) string {
	return brand.Name() + "-claude-base:" + imageSum(locales)
}

// BuildImage builds c's DefaultImage from the Dockerfile, for c's default
// user and the locales its containers name, its output to the caller's
// terminal.
func BuildImage(ctx context.Context, c Config) error {
	s := builtin().over(c.Defaults)
	if err := s.check(); err != nil {
		return err
	}
	locales, err := c.Locales()
	if err != nil {
		return err
	}
	cmd := c.Docker.rawCommand(ctx, "build", "-t", c.DefaultImage(),
		"--build-arg", "USER="+s.User, "--build-arg", "UID="+strconv.Itoa(*s.UID), "--build-arg", "GID="+strconv.Itoa(*s.GID),
		"--build-arg", "LOCALES="+strings.Join(locales, " "),
		"-")
	cmd.Stdin = bytes.NewReader(dockerfile)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}
