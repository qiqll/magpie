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

// NewSignIn is the container a new Claude account signs in in, nil when
// sign-ins run on this machine: the file's signIn is not "container", or
// the feature is off. The container is made only as a sign-in runs
// (Prepare, then the login shim).
func NewSignIn(c Config) (*LoginSpec, error) {
	if !c.Enabled || c.SignIn != "container" {
		return nil, nil
	}
	if !HostOK {
		return nil, errors.New("Claude accounts sign in in containers on a Linux host only")
	}
	spec := builtin().over(c.Defaults)
	spec.uidSet, spec.gidSet = c.Defaults.UID != nil, c.Defaults.GID != nil
	if err := spec.check(); err != nil {
		return nil, fmt.Errorf("%s, defaults: %w", Path(), err)
	}
	if _, err := c.Locales(); err != nil {
		return nil, err
	}
	l := &LoginSpec{Docker: c.Docker, Image: c.Image, Network: c.Network, Spec: spec, Tools: ToolsDir()}
	if l.Image == "" {
		l.Image = c.DefaultImage()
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

// Prepare checks docker is one containers may run on and has the
// containers' network made, as Ensure does for an account's.
func (l *LoginSpec) Prepare(ctx context.Context) error {
	t := &Target{Name: Prefix() + "signin", Docker: l.Docker, Network: l.Network}
	if err := t.daemonOK(ctx); err != nil {
		return err
	}
	if err := doodOK(ctx, t.Docker); err != nil {
		return err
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
