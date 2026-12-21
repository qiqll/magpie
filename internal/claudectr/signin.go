package claudectr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// LoginCommand is the login shim: a new Claude account's `claude auth
// login` (and the `auth status` after it) in a one-off container.
const LoginCommand = "claude-ctr-login"

// LoginEnv carries LoginSpec to the login shim. It is not passed on into
// the container (allowed).
const LoginEnv = "MAGPIE_CTR_LOGIN"

// LoginSpec is a sign-in's container, as the login shim makes it: the
// defaults' spec, the image and network every account's container has.
// The account isn't known until it has signed in, so nothing of one's is
// here: the sign-in's own folder is mounted as the config folder.
type LoginSpec struct {
	Docker Docker `json:"docker"`
	Image  string `json:"image"`
	// Network is the sign-ins' own: the file's network, then -signin
	Network string `json:"network"`
	AddHost string `json:"addHost,omitempty"`
	Spec    Spec   `json:"spec"`
	Tools   string `json:"tools"`
	Claude  string `json:"claude"`
	// Gateway is the network's gateway address, where magpie's proxy, the
	// sign-in's one way out, listens on a Linux host
	Gateway string `json:"-"`
	// NetNS is the rootless daemon's namespace the network is in (Target's)
	NetNS NetNS `json:"-"`
}

// SignInInContainer is whether a new Claude account signs in in a one-off
// container here: the feature on, on a host that runs the containers, and
// signIn "container" or unset — which is the container too (NewSignIn).
func (c Config) SignInInContainer() bool {
	return c.Enabled && HostOK && (c.SignIn == "" || c.SignIn == "container")
}

// NewSignIn is the container a new Claude account signs in in, nil when
// sign-ins run on this machine: the feature is off, or this host runs no
// container and signIn doesn't ask for one. With the feature on here, unset
// is "container": an account's every operation runs in its own container
// (T-385), the sign-in among them. A value that is neither is an error,
// never a sign-in on this machine. The container is made only as a sign-in
// runs (Prepare, then the login shim).
//
// over is what the sign-in's account has of its own, the time zone and
// language it is signed in with (the page's): the account isn't known yet,
// so its accounts.<email> entry is applied to the sign-in only once it is
// (the sign-in keeps what it was given, the same as that entry).
func NewSignIn(c Config, over Spec) (*LoginSpec, error) {
	if !c.Enabled {
		return nil, nil
	}
	if !HostOK {
		if c.SignIn != "container" {
			// no container can run here: the sign-in is this machine's, as
			// it was before the default (macOS and Windows run none)
			return nil, nil
		}
		return nil, errors.New("Claude accounts sign in in containers on a Linux host only")
	}
	if c.SignIn != "" && c.SignIn != "container" {
		return nil, fmt.Errorf("%s: signIn is \"container\" (or unset, which is the same), not %q", Path(), c.SignIn)
	}
	spec := builtin().over(c.Defaults).over(over)
	spec.uidSet, spec.gidSet = c.Defaults.UID != nil || over.UID != nil, c.Defaults.GID != nil || over.GID != nil
	if err := spec.check(); err != nil {
		return nil, fmt.Errorf("%s, defaults: %w", Path(), err)
	}
	locales, err := c.localesWith(&over)
	if err != nil {
		return nil, err
	}
	l := &LoginSpec{Docker: c.Docker, Image: c.Image, Network: c.Network, Spec: spec, Tools: ToolsDir()}
	if l.Image == "" {
		l.Image = imageFor(locales)
	}
	if l.Network == "" {
		l.Network = DefaultNetwork()
	}
	if err := c.checkShared(l.Image, l.Network); err != nil {
		return nil, fmt.Errorf("%s: %w", Path(), err)
	}
	d, err := c.Docker.guarded(policy{image: l.Image, network: l.Network})
	if err != nil {
		return nil, err
	}
	// the sign-ins' own network, apart from every account's
	l.Docker, l.Network = d, l.Network+"-signin"
	claude, err := newestClaude(l.Tools)
	if err != nil {
		return nil, err
	}
	l.Claude = ctrTools() + "/claude/" + claude + "/claude"
	return l, nil
}

// Prepare checks docker is one containers may run on, its image is built,
// and it has the containers' network made, as Ensure does for an account's.
func (l *LoginSpec) Prepare(ctx context.Context) error {
	t := &Target{Name: Prefix() + "signin", Docker: l.Docker, Network: l.Network, Image: l.Image}
	if err := t.daemonOK(ctx); err != nil {
		return err
	}
	if err := doodOK(ctx, t.Docker); err != nil {
		return err
	}
	// a language the sign-in names that the image wasn't made with is an
	// image of its own (imageFor): not built, the sign-in doesn't run in C
	if _, err := t.Docker.out(ctx, "image", "inspect", "-f", "{{.Id}}", l.Image); err != nil {
		return fmt.Errorf("the sign-in's image %s isn't built: `magpie claude-ctr image build` makes it", l.Image)
	}
	if _, err := t.hostAddr(ctx); err != nil {
		return err
	}
	l.Gateway, l.AddHost, l.NetNS = t.Gateway, t.AddHost, t.NetNS
	if t.NetNS.Rootless() {
		l.Spec = l.Spec.rootless()
	}
	return nil
}

// SignInDefaults are the time zone and language a new account's sign-in
// container takes when the sign-in names none: defaults' TZ (the host's
// zone when it names none) and defaults' LANG (en_US.UTF-8 when it names
// none). The sign-in page shows them.
func SignInDefaults(c Config) (tz, lang string) {
	env := builtin().over(c.Defaults).Env
	if lang = env["LANG"]; lang == "" {
		lang = baseLocale
	}
	if tz = env["TZ"]; tz == "" {
		tz = hostZone()
	}
	return tz, lang
}

// EnvValue is LoginEnv's entry for the login shim.
func (l *LoginSpec) EnvValue() string {
	b, _ := json.Marshal(l)
	return LoginEnv + "=" + string(b)
}

func readLoginSpec() (LoginSpec, error) {
	v := os.Getenv(LoginEnv)
	if v == "" {
		return LoginSpec{}, errors.New(LoginEnv + " is not set")
	}
	var l LoginSpec
	if err := json.Unmarshal([]byte(v), &l); err != nil {
		return LoginSpec{}, fmt.Errorf("%s: %w", LoginEnv, err)
	}
	if err := l.Spec.check(); err != nil {
		return LoginSpec{}, fmt.Errorf("%s: %w", LoginEnv, err)
	}
	if l.Claude == "" || l.Tools == "" || !imageRef.MatchString(l.Image) || !networkName.MatchString(l.Network) {
		return LoginSpec{}, errors.New(LoginEnv + " is missing a field")
	}
	return l, nil
}
