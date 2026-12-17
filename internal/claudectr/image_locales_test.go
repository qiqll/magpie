//go:build unix

package claudectr

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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
			"f@x.io": {Env: map[string]string{"LANG": "ca_ES@valencia"}},
			"e@x.io": {},
		},
	}
	got, err := c.Locales()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"ca_ES.UTF-8@valencia", "ca_ES@valencia", "de_DE.UTF-8", "en_US.UTF-8", "ja_JP.UTF-8"}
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

// Each account's container is run with the LANG its entry names, one that
// names none with en_US.UTF-8, and the image the file names makes every one
// of them (T-355's acceptance: de_DE and ja_JP accounts beside a plain one).
func TestEachContainerRunsInTheLocaleItNames(t *testing.T) {
	c := Config{Enabled: true, Accounts: map[string]Spec{
		"de@x.io":    {Enabled: on(), Env: map[string]string{"LANG": "de_DE.UTF-8"}},
		"ja@x.io":    {Enabled: on(), Env: map[string]string{"LANG": "ja_JP.UTF-8"}},
		"plain@x.io": {Enabled: on()},
	}}
	locales, err := c.Locales()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"de_DE.UTF-8", "en_US.UTF-8", "ja_JP.UTF-8"}; !slices.Equal(locales, want) {
		t.Fatalf("locales %q, want %q", locales, want)
	}
	for email, want := range map[string]string{"de@x.io": "de_DE.UTF-8", "ja@x.io": "ja_JP.UTF-8", "plain@x.io": "en_US.UTF-8"} {
		spec, _, ok := c.For(filepath.Join(AccountsDir(), AccountKey(email)))
		if !ok {
			t.Fatalf("%s runs in no container", email)
		}
		args := spec.envArgs()
		if !slices.Contains(args, "LANG="+want) {
			t.Errorf("%s's container env %q, want LANG=%s", email, args, want)
		}
		if !slices.Contains(locales, want) {
			t.Errorf("%s's LANG %s isn't made in the image", email, want)
		}
	}
}

// The Dockerfile's locale loop, run as the build runs it against a part of
// Debian trixie's own SUPPORTED list (glibc 2.41's, "/" as a space), takes
// a locale glibc names with its codeset (de_DE.UTF-8) and one it names
// without (vi_VN, ca_ES@valencia) as LANG spells them, writes each as
// spelled to locale.gen, and stops on one it doesn't know or that isn't
// UTF-8 there (de_DE@euro). T-355 review H1: the loop wanted "$l UTF-8"
// alone, so vi_VN.UTF-8 and ca_ES.UTF-8@valencia stopped the build.
func TestDockerfileLocaleLoop(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	src := string(dockerfile)
	a := strings.Index(src, "for l in $LOCALES; do")
	b := strings.Index(src[a:], "done") + a + len("done")
	if a < 0 || b < a {
		t.Fatal("no locale loop in the Dockerfile")
	}
	var loop []string
	for _, l := range strings.Split(src[a:b], "\n") {
		l = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(l), `\`))
		loop = append(loop, l)
	}
	supported, _ := filepath.Abs(filepath.Join("testdata", "debian-SUPPORTED"))
	run := func(locales string) (string, error) {
		gen := filepath.Join(t.TempDir(), "locale.gen")
		script := strings.ReplaceAll(strings.Join(loop, " "), "/etc/locale.gen", gen)
		cmd := exec.Command(sh, "-c", script)
		cmd.Env = append(os.Environ(), "LOCALES="+locales, "SUPPORTED="+supported)
		out, err := cmd.CombinedOutput()
		got, _ := os.ReadFile(gen)
		return string(got), fmt.Errorf("%w: %s", err, out)
	}
	got, err := run("de_DE.UTF-8 en_US.UTF-8 vi_VN.UTF-8 ca_ES.UTF-8@valencia ca_ES@valencia sr_RS.UTF-8@latin")
	if want := "de_DE.UTF-8 UTF-8\nen_US.UTF-8 UTF-8\nvi_VN.UTF-8 UTF-8\nca_ES.UTF-8@valencia UTF-8\nca_ES@valencia UTF-8\nsr_RS.UTF-8@latin UTF-8\n"; got != want {
		t.Fatalf("locale.gen %q (%v), want %q", got, err, want)
	}
	for _, bad := range []string{"de_DE@euro", "xx_YY.UTF-8"} {
		if _, err := run("en_US.UTF-8 " + bad); !strings.Contains(err.Error(), "not a UTF-8 locale glibc knows") {
			t.Errorf("%s: %v, want the build stopped", bad, err)
		}
	}
	// and Locales spells them as the loop takes them
	c := Config{Accounts: map[string]Spec{"a@x.io": {Env: map[string]string{"LANG": "ca_ES@valencia", "LC_TIME": "vi_VN.utf8"}}}}
	if l, err := c.Locales(); err != nil || !slices.Equal(l, []string{"ca_ES@valencia", "en_US.UTF-8", "vi_VN.UTF-8"}) {
		t.Fatalf("locales %q %v", l, err)
	}
	if _, err := (Config{Accounts: map[string]Spec{"a@x.io": {Env: map[string]string{"LANG": "de_DE"}}}}).Locales(); err == nil {
		t.Fatal("a bare de_DE (ISO-8859-1) was taken")
	}
}

// A container made from other settings isn't removed while the image it
// would be made again from isn't built (T-355 review H2): a magpie whose
// Dockerfile changed, or a locale named since, would otherwise remove
// every idle container and make none. It is removed once the image is.
func TestCtrReconcileKeepsAContainerUntilItsImageIsBuilt(t *testing.T) {
	dir := ctrDocker(t)
	ctrToolsHere(t, "1.2.3")
	forgetUse(t)
	c := Config{Enabled: true, Accounts: map[string]Spec{"changed@x.io": {Enabled: on()}}}
	saveConfig(t, c)
	saved(t, "changed@x.io")
	name := Prefix() + AccountKey("changed@x.io")
	t.Cleanup(func() { Forget(name) })
	lastUsed.Lock()
	if lastUsed.at == nil {
		lastUsed.at = map[string]time.Time{}
	}
	lastUsed.at[name] = time.Now().Add(-time.Hour)
	lastUsed.Unlock()
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(psLine("changed@x.io", "stale", "running")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "noimage"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Reconcile(context.Background(), "1.2.3", func(string) bool { return false }, nil); err != nil {
		t.Fatal(err)
	}
	if log := read(t, filepath.Join(dir, "log")); removed(log, name) {
		t.Fatalf("removed with its image not built:\n%s", log)
	}
	os.Remove(filepath.Join(dir, "noimage"))
	if _, err := Reconcile(context.Background(), "1.2.3", func(string) bool { return false }, nil); err != nil {
		t.Fatal(err)
	}
	if log := read(t, filepath.Join(dir, "log")); !removed(log, name) {
		t.Fatalf("not made again once its image was built:\n%s", log)
	}
}
