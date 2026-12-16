// Package claudectr runs a saved Claude account's Claude Code in a
// container of its own (docs/subsystems/claude-containers.md): one
// long-running container an account, each run a `docker exec` through a
// host shim (claude-ctr-exec) and an in-container wrapper (claude-ctr-run)
// that end the run's processes inside, which killing the docker CLI
// doesn't.
//
// The settings are a file of their own, claude-containers.json beside
// settings.json, never settings.json itself: an account runs in a
// container only when the file turns it on.
package claudectr

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/filelock"
	"github.com/yetone/magpie/internal/lazyre"
	"github.com/yetone/magpie/internal/settings"
)

// Config is claude-containers.json.
type Config struct {
	// Enabled turns the whole feature on; an account runs in a container
	// only when this is on and its own entry is too
	Enabled bool   `json:"enabled"`
	Docker  Docker `json:"docker"`
	// Image is the image every account's container is made from: the one
	// `magpie claude-ctr image build` makes when "" (DefaultImage)
	Image string `json:"image,omitempty"`
	// Network is the docker network the containers are on (DefaultNetwork
	// when "")
	Network string `json:"network,omitempty"`
	// Callback is where the MCP callback listener binds: "" or "auto" for
	// the network's gateway address (Linux), else host:port
	Callback string `json:"callback,omitempty"`
	// SignIn is where a new Claude account signs in: "container" for a
	// one-off container of Defaults (the code its page shows pasted), and
	// unset is the same while Enabled is on a host that runs the
	// containers (NewSignIn). On a host that runs none, anything but
	// "container" is this machine's Claude Code; elsewhere another value
	// is refused.
	SignIn   string `json:"signIn,omitempty"`
	Defaults Spec   `json:"defaults"`
	// Accounts are by the account's email, each over Defaults
	Accounts map[string]Spec `json:"accounts,omitempty"`
}

// Docker is how the docker CLI is run.
type Docker struct {
	CLI     string `json:"cli,omitempty"`     // "docker" when ""
	Context string `json:"context,omitempty"` // --context
	Host    string `json:"host,omitempty"`    // -H
	// Via is the socket of magpie's guard in front of the daemon
	// (guard.go), which the CLI is pointed at: set by magpie for the
	// shims, never read from the file (Load)
	Via string `json:"via,omitempty"`
}

// policy is what c's containers are made from, for a guard.
func (c Config) policy() policy {
	p := policy{image: c.Image, network: c.Network}
	if p.image == "" {
		p.image = c.DefaultImage()
	}
	if p.network == "" {
		p.network = DefaultNetwork()
	}
	return p
}

// Spec is what an account's container is: Defaults, an account's entry
// over them field by field.
type Spec struct {
	Enabled   *bool             `json:"enabled,omitempty"`
	CPUs      float64           `json:"cpus,omitempty"`
	MemoryMiB int               `json:"memoryMiB,omitempty"`
	PidsLimit int               `json:"pidsLimit,omitempty"`
	User      string            `json:"user,omitempty"`
	UID       *int              `json:"uid,omitempty"`
	GID       *int              `json:"gid,omitempty"`
	Home      string            `json:"home,omitempty"`
	WorkDir   string            `json:"workDir,omitempty"`
	Hostname  string            `json:"hostname,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	// IdleStopMinutes stops a container that has run nothing this long
	// (0, or -1 over defaults: never), judged at each look (every 10
	// minutes); the next run starts it again
	IdleStopMinutes int `json:"idleStopMinutes,omitempty"`
	// uidSet and gidSet are whether the file sets uid and gid: a rootless
	// daemon runs a container as 0 otherwise (rootless)
	uidSet, gidSet bool
}

// builtin is what a Spec left unset is: a plain developer's box (the
// design's §11), not magpie's.
func builtin() Spec {
	uid, gid := 1000, 1000
	return Spec{CPUs: 1, MemoryMiB: 1024, PidsLimit: 512, User: "dev", UID: &uid, GID: &gid,
		Home: "/home/dev", WorkDir: "/home/dev/work", Hostname: "devbox",
		Env: map[string]string{"LANG": "en_US.UTF-8", "SHELL": "/bin/bash"}}
}

// over is s with o's set fields over it.
func (s Spec) over(o Spec) Spec {
	if o.Enabled != nil {
		s.Enabled = o.Enabled
	}
	if o.CPUs > 0 {
		s.CPUs = o.CPUs
	}
	if o.MemoryMiB > 0 {
		s.MemoryMiB = o.MemoryMiB
	}
	if o.PidsLimit > 0 {
		s.PidsLimit = o.PidsLimit
	}
	if o.User != "" {
		s.User = o.User
	}
	if o.UID != nil {
		s.UID = o.UID
	}
	if o.GID != nil {
		s.GID = o.GID
	}
	if o.Home != "" {
		s.Home = o.Home
	}
	if o.WorkDir != "" {
		s.WorkDir = o.WorkDir
	}
	if o.Hostname != "" {
		s.Hostname = o.Hostname
	}
	if o.IdleStopMinutes != 0 {
		s.IdleStopMinutes = o.IdleStopMinutes
	}
	if len(o.Env) > 0 {
		env := maps.Clone(s.Env)
		if env == nil {
			env = map[string]string{}
		}
		maps.Copy(env, o.Env)
		s.Env = env
	}
	return s
}

// Path is claude-containers.json's.
func Path() string { return filepath.Join(settings.Dir(), "claude-containers.json") }

// AccountsDir holds the saved Claude accounts' config directories, each
// named by AccountKey (provider's claudeDirsRoot): an account removed, or
// handed over to Claude Code itself, has none there.
func AccountsDir() string { return filepath.Join(settings.Dir(), "claude-accounts") }

// Load reads the file: a Config with nothing on when there is none. A
// file that can't be read or parsed is an error, never "off": which
// accounts run in a container is then unknown, and their runs are refused
// rather than started on this machine.
func Load() (Config, error) {
	b, err := os.ReadFile(Path())
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", Path(), err)
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, fmt.Errorf("%s: %w", Path(), err)
	}
	// the guard is magpie's to set: a file naming one would go around it
	c.Docker.Via = ""
	return c, nil
}

// encode is the file's bytes for c.
func encode(c Config) ([]byte, error) {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// Save writes c, through a temp file of its own, synced, renamed over the
// old: two magpies saving at once (a sign-in and `magpie claude-ctr` in
// another window) never publish each other's half-written file.
func Save(c Config) error {
	b, err := encode(c)
	if err != nil {
		return err
	}
	dir := filepath.Dir(Path())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".claude-containers-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, Path()); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Update reads the file, lets f change it and saves it, all under the lock
// of a file beside it: a sign-in turning an account's container on and a
// `magpie claude-ctr` run in another window don't lose each other's
// change, and a file that can't be read is an error with nothing written.
// A change that leaves the file as it was writes nothing: a sign-in with
// the containers off doesn't make the file for a feature never turned on.
func Update(f func(*Config) error) error {
	unlock, _ := filelock.Lock(Path()+".lock", filelock.Wait)
	defer unlock()
	c, err := Load()
	if err != nil {
		return err
	}
	before, err := encode(c)
	if err != nil {
		return err
	}
	if err := f(&c); err != nil {
		return err
	}
	after, err := encode(c)
	if err != nil {
		return err
	}
	if bytes.Equal(before, after) {
		return nil
	}
	return Save(c)
}

// AccountKey is the name of a saved account's config directory
// (provider's claudeAccountDir): its email's SHA-256, lower-cased and
// trimmed, the first 16 hex digits.
func AccountKey(email string) string {
	return sha256Hex(strings.ToLower(strings.TrimSpace(email)))[:16]
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Entry is the accounts key that names user in c: the account's name whole
// (AccountKey), or a Team or Enterprise seat named by its email alone
// ("me@x.com · Acme"), which is one account while only one seat has that
// email. "" and false when c names no such account.
func (c Config) Entry(user string) (string, bool) {
	if key, ok := c.ExactEntry(user); ok {
		return key, true
	}
	if seats := c.SeatEntries(user); len(seats) == 1 {
		return seats[0], true
	}
	return "", false
}

// ExactEntry is the accounts key that names user whole (AccountKey): a Team
// or Enterprise seat only under that name, never by its email alone, which
// names the account of its own beside it when there is one (T-384). "" and
// false when c has no entry under that name.
func (c Config) ExactEntry(user string) (string, bool) {
	user = strings.TrimSpace(user)
	if user == "" {
		return "", false
	}
	key := AccountKey(user)
	for k := range c.Accounts {
		if AccountKey(k) == key {
			return k, true
		}
	}
	return "", false
}

// SeatEntries are the accounts keys that are seats of user's email, by
// name: "me@x.com · Acme" for "me@x.com". Two of them are two accounts,
// and which one an email means is unknown.
func (c Config) SeatEntries(user string) []string {
	user = strings.TrimSpace(user)
	if user == "" {
		return nil
	}
	var keys []string
	for k := range c.Accounts {
		if email, _, seat := strings.Cut(k, " · "); seat && strings.EqualFold(strings.TrimSpace(email), user) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

// For is the spec of the account whose config directory is configDir,
// and whether it runs in a container: the feature on, and its entry there
// with enabled not false. The user's own account (configDir "") never does.
func (c Config) For(configDir string) (Spec, string, bool) {
	if !c.Enabled || configDir == "" {
		return Spec{}, "", false
	}
	key := filepath.Base(filepath.Clean(configDir))
	for email, s := range c.Accounts {
		if AccountKey(email) != key {
			continue
		}
		spec := builtin().over(c.Defaults).over(s)
		spec.uidSet, spec.gidSet = c.Defaults.UID != nil || s.UID != nil, c.Defaults.GID != nil || s.GID != nil
		if spec.Enabled == nil || !*spec.Enabled {
			// an entry for an override alone runs nothing
			return Spec{}, "", false
		}
		return spec, email, true
	}
	return Spec{}, "", false
}

var (
	userName = lazyre.New(`^[a-z_][a-z0-9_-]{0,31}$`)
	hostName = lazyre.New(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	envName  = lazyre.New(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// secretName is a variable's name that says it holds a secret
	secretName = lazyre.New(`(?i)(TOKEN|KEY|SECRET|PASSWORD|PASSWD|CREDENTIAL|AUTH)`)
	// imageRef and networkName are what docker takes as one, never a flag
	imageRef    = lazyre.New(`^[a-z0-9][a-z0-9._/:@-]*$`)
	networkName = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
)

// checkShared is whether c's settings that every container shares can
// be given to docker: an image and a network docker reads as such, never
// as a flag, and a network of the containers' own (host, none or another
// container's would share this computer's or another's loopback).
func (c Config) checkShared(image, network string) error {
	switch {
	case !imageRef.MatchString(image):
		return fmt.Errorf("image %q is not an image reference", image)
	case !networkName.MatchString(network):
		return fmt.Errorf("network %q is not a network name", network)
	case network == "host" || network == "none" || network == "bridge" || network == "default":
		return fmt.Errorf("network %q is not one of the containers' own", network)
	}
	return nil
}

// check is whether s can make a container: every path absolute and
// clean, names a shell would take, no variable magpie sets for a run.
func (s Spec) check() error {
	switch {
	case !userName.MatchString(s.User):
		return fmt.Errorf("user %q is not a user name", s.User)
	case s.UID == nil || s.GID == nil || *s.UID < 0 || *s.GID < 0:
		return errors.New("uid and gid are numbers from 0")
	case !hostName.MatchString(s.Hostname):
		return fmt.Errorf("hostname %q is not a host name", s.Hostname)
	case !cleanAbs(s.Home):
		return fmt.Errorf("home %q is not an absolute path", s.Home)
	case !cleanAbs(s.WorkDir):
		return fmt.Errorf("workDir %q is not an absolute path", s.WorkDir)
	case s.WorkDir == s.Home || !strings.HasPrefix(s.WorkDir, s.Home+"/"):
		return fmt.Errorf("workDir %q is not a folder inside home %q", s.WorkDir, s.Home)
	case strings.HasPrefix(s.WorkDir+"/", s.Home+"/.claude/"):
		return fmt.Errorf("workDir %q is inside the account's folder", s.WorkDir)
	case s.CPUs <= 0 || s.MemoryMiB < 128 || s.PidsLimit < 32:
		return errors.New("cpus, memoryMiB (128 at least) and pidsLimit (32 at least) are needed")
	}
	for k, v := range s.Env {
		if !envName.MatchString(k) || strings.ContainsAny(v, "\x00\n") {
			return fmt.Errorf("env %q is not a variable", k)
		}
		switch strings.ToUpper(k) {
		case "HOME", "USER", "PATH", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN":
			return fmt.Errorf("env %s is the container's own, not one to set", k)
		}
		if secretName.MatchString(k) {
			// the container's env is on docker run's command line and in
			// docker inspect: no place for a secret
			return fmt.Errorf("env %s looks like a secret, which the container's settings don't carry", k)
		}
	}
	return nil
}

func cleanAbs(p string) bool {
	return strings.HasPrefix(p, "/") && path.Clean(p) == p && p != "/" && !strings.ContainsAny(p, ":\x00\n")
}
