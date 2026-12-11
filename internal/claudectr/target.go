package claudectr

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/appdir"
	"github.com/yetone/magpie/internal/brand"
	"github.com/yetone/magpie/internal/claudecode"
	"github.com/yetone/magpie/internal/lazyre"
)

// Where a container has magpie's files. None of these is a host path, nor
// names magpie: Claude Code tells Anthropic its config folder in some
// permission modes (T-304 spike, 5f), and a run's file arguments name the
// run's folder.
const (
	ctrRunRoot = "/var/tmp/run"
	ctrPids    = "/run/runs"
)

// ctrConfig is where an account's config directory is in its container.
func (s Spec) ctrConfig() string { return s.Home + "/.claude" }

// ctrTools is where the tools are in a container: Claude Code's builds and
// a Linux magpie, read-only.
func ctrTools() string { return "/opt/" + brand.Name() }

// Map is a host folder and where a container sees it. Mount is whether
// the container has it mounted; the work folder isn't, the container has
// one of its own.
type Map struct {
	Host  string `json:"host"`
	Ctr   string `json:"ctr"`
	Mount bool   `json:"mount,omitempty"`
}

// Target is one account's container, as a run is made in it.
type Target struct {
	Name    string // the container's
	Account string // AccountKey
	Email   string
	Spec    Spec
	Docker  Docker
	Image   string
	// Network is the account's own: the file's network, then -<key>
	Network string
	// ConfigDir and RunRoot are the account's folders on the host; Tools
	// the host's tools folder
	ConfigDir, RunRoot, Tools string
	// HostWork is magpie's work folder on the host (the gateway's
	// claudeWorkDir), the container's WorkDir in a run
	HostWork string
	// Claude and Helper are Claude Code and magpie as the container runs
	// them
	Claude, Helper string
	// AddHost is what host.docker.internal is in the container: an
	// address, or host-gateway
	AddHost string
	// Gateway is the containers' network's gateway address, "" where
	// docker names none
	Gateway string
	// NetNS is the rootless daemon's namespace the network is in, the
	// zero NetNS for this computer's own (hostAddr)
	NetNS NetNS
	// net is the network as hostAddr found it
	net netInfo
	// Callback is the base URL a run's MCP helper calls back on, set
	// once the listener is up
	Callback string
	maps     []Map // mountList and the work folder, each host path's real path too
	// mountList are the mounts as given
	mountList []Map
	Every     int // lease touch, ms
	TTL       int // lease time to live, ms
	Pids      string
}

// Prefix starts every container's name: the brand's, then -claude-.
func Prefix() string { return brand.Name() + "-claude-" }

// DefaultImage is the image `magpie claude-ctr image build` makes for a
// file that names no locale but en_US.UTF-8 (Config.DefaultImage).
func DefaultImage() string { return Config{}.DefaultImage() }

// DefaultNetwork is the network the containers are on unless the file
// names one.
func DefaultNetwork() string { return brand.Name() + "-claude" }

// ToolsDir holds Claude Code's Linux builds and a Linux magpie, mounted
// read-only in every container.
func ToolsDir() string { return filepath.Join(appdir.Cache(), "claude-ctr-tools") }

// runsDir holds each account's run folders, mounted in its container
// alone: a temp folder shared by every account would let one account's
// Claude Code read another's callback token.
func runsDir() string { return filepath.Join(appdir.Cache(), "claude-ctr-runs") }

var versionName = lazyre.New(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,63}$`)

// runIDRe is a run's id: the shim's, or the gateway's (RunEnv).
var runIDRe = lazyre.New(`^[0-9a-f]{1,32}$`)

// NewTarget is the container of the account whose config directory is
// configDir, from c; nil when the account doesn't run in one. version is
// this magpie's: the container runs the Linux magpie of the same version.
func NewTarget(c Config, configDir, hostWork, version string) (*Target, error) {
	spec, email, on := c.For(configDir)
	if !on {
		return nil, nil
	}
	if err := spec.check(); err != nil {
		return nil, fmt.Errorf("%s, account %s: %w", Path(), email, err)
	}
	if _, err := c.Locales(); err != nil {
		// the image is named by every account's locales: one written wrong
		// would put every container on another image, in C (T-355 review M1)
		return nil, err
	}
	if !versionName.MatchString(version) {
		return nil, fmt.Errorf("magpie's version %q can't name a tools folder", version)
	}
	key := AccountKey(email)
	t := &Target{
		Name: Prefix() + key, Account: key, Email: email, Spec: spec, Docker: c.Docker,
		Image: c.Image, Network: c.Network,
		ConfigDir: filepath.Clean(configDir), RunRoot: filepath.Join(runsDir(), key), Tools: ToolsDir(),
		HostWork: hostWork, Every: 2000, TTL: 15000, Pids: ctrPids,
	}
	if t.Image == "" {
		t.Image = c.DefaultImage()
	}
	if t.Network == "" {
		t.Network = DefaultNetwork()
	}
	if err := c.checkShared(t.Image, t.Network); err != nil {
		return nil, fmt.Errorf("%s: %w", Path(), err)
	}
	// docker through magpie's guard, which makes a container of this
	// image only, on a network of the account's own
	d, err := c.Docker.guarded(policy{image: t.Image, network: t.Network})
	if err != nil {
		return nil, err
	}
	t.Docker, t.Network = d, t.Network+"-"+key
	claude, err := newestClaude(t.Tools)
	if err != nil {
		return nil, err
	}
	if err := helperFor(t.Tools, version); err != nil {
		return nil, err
	}
	t.Claude = ctrTools() + "/claude/" + claude + "/claude"
	t.Helper = ctrTools() + "/bin/" + version + "/" + brand.Name()
	t.mountList = []Map{
		{Host: t.ConfigDir, Ctr: spec.ctrConfig(), Mount: true},
		{Host: t.RunRoot, Ctr: ctrRunRoot, Mount: true},
		{Host: t.Tools, Ctr: ctrTools(), Mount: true},
	}
	t.maps = mapsOf(t.mountList)
	if hostWork != "" {
		t.maps = append(t.maps, mapsOf([]Map{{Host: filepath.Clean(hostWork), Ctr: spec.WorkDir}})...)
	}
	return t, nil
}

// mapsOf is ms with each host path's real path too (macOS's /var is
// /private/var), longest host path first so a folder inside another maps
// by its own.
func mapsOf(ms []Map) []Map {
	var out []Map
	for _, m := range ms {
		out = append(out, m)
		if r, err := filepath.EvalSymlinks(m.Host); err == nil && r != m.Host {
			out = append(out, Map{Host: r, Ctr: m.Ctr, Mount: m.Mount})
		}
	}
	slices.SortStableFunc(out, func(a, b Map) int { return len(b.Host) - len(a.Host) })
	return out
}

// helperFor has the Linux magpie of version in the tools folder: this
// magpie itself on a Linux host, copied there when it updated (a run of
// every account in a container failed until someone ran tools update);
// elsewhere tools update puts it there.
func helperFor(tools, version string) error {
	p := filepath.Join(tools, "bin", version, brand.Name())
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	if runtime.GOOS == "linux" {
		if self, err := os.Executable(); err == nil && copyHelper(self, filepath.Dir(p)) == nil {
			return nil
		}
	}
	return fmt.Errorf("no Linux magpie %s for the containers in %s: run `magpie claude-ctr tools update`", version, tools)
}

// ContainerOf is email's container as docker knows it, for status and
// recreate: its name and how docker is reached, with nothing checked.
func ContainerOf(c Config, email string) *Target {
	key := AccountKey(email)
	return &Target{Name: Prefix() + key, Account: key, Email: email, Docker: c.Docker, RunRoot: filepath.Join(runsDir(), key)}
}

// newestClaude is the newest Claude Code build in the tools folder; one
// over claudecode.Highest only when there is no other, as its tap isn't
// loaded (T-344).
func newestClaude(tools string) (string, error) {
	ents, _ := os.ReadDir(filepath.Join(tools, "claude"))
	best := ""
	for _, e := range ents {
		if !e.IsDir() || !versionName.MatchString(e.Name()) {
			continue
		}
		if _, err := os.Stat(filepath.Join(tools, "claude", e.Name(), "claude")); err != nil {
			continue
		}
		if best == "" || claudecode.Better(e.Name(), best) {
			best = e.Name()
		}
	}
	if best == "" {
		return "", fmt.Errorf("no Claude Code for the containers in %s: run `magpie claude-ctr tools update`", tools)
	}
	return best, nil
}

// newerVersion compares dotted versions number by number.
func newerVersion(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		x, e1 := strconv.Atoi(as[i])
		y, e2 := strconv.Atoi(bs[i])
		if e1 != nil || e2 != nil {
			return as[i] > bs[i]
		}
		if x != y {
			return x > y
		}
	}
	return len(as) > len(bs)
}

// Map is where the container sees host path p: p itself when no folder
// of the container's holds it.
func (t *Target) Map(p string) string {
	if c, ok := mapPath(t.maps, p); ok {
		return c
	}
	return p
}

func mapPath(ms []Map, p string) (string, bool) {
	if p == "" {
		return "", false
	}
	for _, m := range ms {
		if p == m.Host {
			return m.Ctr, true
		}
		if rest, ok := strings.CutPrefix(p, m.Host+string(filepath.Separator)); ok {
			return m.Ctr + "/" + filepath.ToSlash(rest), true
		}
	}
	return "", false
}

// user is --user's value.
func (s Spec) user() string { return strconv.Itoa(*s.UID) + ":" + strconv.Itoa(*s.GID) }

// labels mark a container as an account's; they stay on this machine.
func (t *Target) labels() []string {
	return []string{"magpie.claude.account=" + t.Account, "magpie.spec=" + t.Hash()}
}

// Hash is what the container was made from: a container whose label
// differs was made from other settings.
func (t *Target) Hash() string {
	spec := t.Spec
	// when it stops is no setting of the container's own
	spec.IdleStopMinutes = 0
	b, _ := json.Marshal(struct {
		Spec                    Spec
		Image, Network, AddHost string
		Maps                    []Map
	}{spec, t.Image, t.Network, t.AddHost, t.mounts()})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:12]
}

// mounts are the container's mounts, by the paths magpie gave them.
func (t *Target) mounts() []Map {
	out := slices.Clone(t.mountList)
	slices.SortFunc(out, func(a, b Map) int { return strings.Compare(a.Ctr, b.Ctr) })
	return out
}

// createArgs are `docker run`'s, after the CLI's own flags: no token, no
// account's secret; every run's are given to its exec alone.
func (t *Target) createArgs() []string {
	s := t.Spec
	args := append([]string{"run", "-d", "--pull", "never", "--init", "--restart", "unless-stopped", "--name", t.Name},
		s.hardened()...)
	args = append(args, "--tmpfs", ctrPids+":size=1m,mode=0700,uid="+strconv.Itoa(*s.UID)+",gid="+strconv.Itoa(*s.GID),
		"--network", t.Network)
	for _, m := range t.mounts() {
		mode := "rw"
		if m.Ctr == ctrTools() {
			mode = "ro"
		}
		args = append(args, "-v", m.Host+":"+m.Ctr+":"+mode)
	}
	if t.AddHost != "" {
		args = append(args, "--add-host", "host.docker.internal:"+t.AddHost)
	}
	args = append(args, s.envArgs()...)
	for _, l := range t.labels() {
		args = append(args, "--label", l)
	}
	return append(args, "-w", s.WorkDir, t.Image, "sleep", "infinity")
}

// hardened are the flags every container of s is made with, a sign-in's
// too: its user, limits and a home of its own, nothing of the system
// writable.
func (s Spec) hardened() []string {
	return []string{"--hostname", s.Hostname,
		"--user", s.user(),
		"--cpus", strconv.FormatFloat(s.CPUs, 'f', -1, 64),
		"--memory", strconv.Itoa(s.MemoryMiB) + "m", "--memory-swap", strconv.Itoa(s.MemoryMiB) + "m",
		"--pids-limit", strconv.Itoa(s.PidsLimit),
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--read-only",
		"--tmpfs", "/tmp:size=512m,mode=1777",
		// home is the container's own, gone with it: the account's state is
		// in its config folder, mounted inside
		"--tmpfs", s.Home + ":size=256m,mode=0700,uid=" + strconv.Itoa(*s.UID) + ",gid=" + strconv.Itoa(*s.GID),
	}
}

// envArgs are the container's own variables: its user's, and the spec's.
func (s Spec) envArgs() []string {
	env := map[string]string{"HOME": s.Home, "USER": s.User, "LOGNAME": s.User}
	for k, v := range s.Env {
		env[k] = v
	}
	if _, ok := env["TZ"]; !ok {
		if tz := hostZone(); tz != "" {
			env["TZ"] = tz
		}
	}
	var args []string
	for _, k := range sortedKeys(env) {
		// the spec's values aren't secrets: the container's settings
		args = append(args, "-e", k+"="+env[k])
	}
	return args
}

func sortedKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

// hostZone is this machine's zone by name (TZ, else /etc/localtime's
// link), "" when it has none: the container's dates follow the host's.
func hostZone() string {
	if tz := os.Getenv("TZ"); tz != "" && !strings.HasPrefix(tz, ":") && !strings.HasPrefix(tz, "/") {
		return tz
	}
	l, err := os.Readlink("/etc/localtime")
	if err != nil {
		return ""
	}
	if _, z, ok := strings.Cut(l, "zoneinfo/"); ok {
		return z
	}
	return ""
}

// ShimSpec is what the shim is told of the container, in ShimEnv.
type ShimSpec struct {
	Docker  Docker `json:"docker"`
	Name    string `json:"name"`
	User    string `json:"user"`
	Helper  string `json:"helper"`
	Maps    []Map  `json:"maps"`
	Work    string `json:"work"`
	RunRoot string `json:"runRoot"`
	Pids    string `json:"pids"`
	Every   int    `json:"every"`
	TTL     int    `json:"ttl"`
	// MemoryMiB is the container's memory, which bounds how many of its
	// runs it holds (the gateway's room for it)
	MemoryMiB int `json:"memoryMiB,omitempty"`
}

// ShimEnv carries ShimSpec to the shim. It is not passed on into the
// container (allowed).
const ShimEnv = "MAGPIE_CTR_SPEC"

// RunEnv names a run's id for the shim to use, so the gateway that set it
// finds the run's pid in the container (RunPID). It is not passed on.
const RunEnv = "MAGPIE_CTR_RUN"

// ShimSpec is t's.
func (t *Target) ShimSpec() ShimSpec {
	return ShimSpec{Docker: t.Docker, Name: t.Name, User: t.Spec.user(), Helper: t.Helper, Maps: t.maps,
		Work: t.Spec.WorkDir, RunRoot: t.RunRoot, Pids: t.Pids, Every: t.Every, TTL: t.TTL, MemoryMiB: t.Spec.MemoryMiB}
}

// ShimEnvValue is ShimEnv's entry for a run in t.
func (t *Target) ShimEnvValue() string {
	b, _ := json.Marshal(t.ShimSpec())
	return ShimEnv + "=" + string(b)
}

func readShimSpec() (ShimSpec, error) { return ParseShimSpec(os.Getenv(ShimEnv)) }

// ParseShimSpec is ShimEnv's value v, as the shim reads it.
func ParseShimSpec(v string) (ShimSpec, error) {
	if v == "" {
		return ShimSpec{}, errors.New(ShimEnv + " is not set")
	}
	var s ShimSpec
	if err := json.Unmarshal([]byte(v), &s); err != nil {
		return ShimSpec{}, fmt.Errorf("%s: %w", ShimEnv, err)
	}
	if s.Name == "" || s.Helper == "" || s.RunRoot == "" || s.Pids == "" || s.Every <= 0 || s.TTL <= 0 {
		return ShimSpec{}, errors.New(ShimEnv + " is missing a field")
	}
	return s, nil
}
