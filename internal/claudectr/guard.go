package claudectr

// The guard: magpie's own docker socket in front of the daemon's. Every
// docker CLI magpie runs for the containers (the gateway's, the shim's,
// the login shim's, the CLI's) is pointed at it (DOCKER_HOST), never at
// the daemon, and it lets through only what magpie does with the
// accounts' containers: a container named <brand>-claude-… and labelled
// as an account's (or a sign-in's), made from the one image, on its own
// network, with no mount but its account's folder, its run folder and the
// tools (read-only), and nothing privileged (no --privileged, host
// network, pid, ipc or uts, added capability or device). The daemon's
// socket is the host's root, unless rootless: a bug or a setting that got
// into a docker command line can't turn it into more than that.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/lazyre"
)

// policy is what a guard lets a container be made from: the image, and
// the networks' name (each container's is <network>-<account key>, a
// sign-in's <network>-signin). A guard with neither makes nothing; it
// serves magpie's work with containers already made (exec, inspect,
// stop, rm).
type policy struct{ image, network string }

type guard struct {
	upstream string // the daemon's socket
	pol      policy
	sock     string
	dir      string
	rp       *httputil.ReverseProxy
	client   *http.Client
}

var guards struct {
	sync.Mutex
	m map[string]*guard
}

// guarded is d as the docker CLI is run through a guard of pol: its Via
// set. One already guarded is as it is. The file's docker settings (its
// context or host) say which daemon the guard is in front of.
func (d Docker) guarded(pol policy) (Docker, error) {
	if d.Via != "" {
		return d, nil
	}
	if d.CLI != "" && filepath.Base(d.CLI) != "docker" {
		// another program needn't take DOCKER_HOST, and would reach the
		// daemon around the guard
		return Docker{}, fmt.Errorf("docker's cli %q isn't a docker CLI", d.CLI)
	}
	up, err := d.upstream()
	if err != nil {
		return Docker{}, err
	}
	key := up + "\x00" + pol.image + "\x00" + pol.network
	guards.Lock()
	defer guards.Unlock()
	g := guards.m[key]
	if g != nil {
		if _, err := os.Stat(g.sock); err != nil {
			// its socket gone (a tmp cleaner): another
			g = nil
		}
	}
	if g == nil {
		if g, err = startGuard(up, pol); err != nil {
			return Docker{}, err
		}
		if guards.m == nil {
			guards.m = map[string]*guard{}
		}
		guards.m[key] = g
	}
	return Docker{CLI: d.CLI, Via: g.sock}, nil
}

// daemonSocket is the socket of the daemon d's docker reaches: its
// guard's upstream when it has one of this process's (a guarded Docker
// keeps no host or context of the file's), else d's own (upstream).
func (d Docker) daemonSocket() (string, error) {
	if d.Via != "" {
		guards.Lock()
		defer guards.Unlock()
		for _, g := range guards.m {
			if g.sock == d.Via {
				return g.upstream, nil
			}
		}
	}
	return d.upstream()
}

// CloseGuards removes this process's guards' sockets, as a command that
// ran docker for the containers ends (an internal one, the CLI's).
func CloseGuards() {
	guards.Lock()
	defer guards.Unlock()
	for k, g := range guards.m {
		_ = os.RemoveAll(g.dir)
		delete(guards.m, k)
	}
}

// upstream is the unix socket of the daemon d names: its host, its
// context's, DOCKER_HOST, the current context's (DOCKER_CONTEXT, the
// CLI's config), or the default socket. Only a unix socket is guarded: a
// daemon over TCP or SSH is refused.
func (d Docker) upstream() (string, error) {
	host := d.Host
	if host == "" && d.Context == "" {
		host = os.Getenv("DOCKER_HOST")
	}
	if host == "" {
		name := d.Context
		if name == "" {
			name = os.Getenv("DOCKER_CONTEXT")
		}
		if name == "" {
			var cfg struct{ CurrentContext string }
			if b, err := os.ReadFile(filepath.Join(dockerConfigDir(), "config.json")); err == nil {
				_ = json.Unmarshal(b, &cfg)
			}
			name = cfg.CurrentContext
		}
		h, err := contextHost(name)
		if err != nil {
			return "", err
		}
		host = h
	}
	if host == "" {
		host = "unix:///var/run/docker.sock"
	}
	p, ok := strings.CutPrefix(host, "unix://")
	if !ok || !filepath.IsAbs(p) {
		return "", fmt.Errorf("docker at %s isn't a unix socket on this computer, which magpie's guard in front of docker needs", host)
	}
	return filepath.Clean(p), nil
}

func dockerConfigDir() string {
	if d := os.Getenv("DOCKER_CONFIG"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".docker")
}

// contextHost is the docker endpoint of the context name, "" for the
// default one.
func contextHost(name string) (string, error) {
	if name == "" || name == "default" {
		return "", nil
	}
	sum := sha256Hex(name)
	b, err := os.ReadFile(filepath.Join(dockerConfigDir(), "contexts", "meta", sum, "meta.json"))
	if err != nil {
		return "", fmt.Errorf("docker context %q: %w", name, err)
	}
	var meta struct {
		Endpoints map[string]struct{ Host string }
	}
	if err := json.Unmarshal(b, &meta); err != nil {
		return "", fmt.Errorf("docker context %q: %w", name, err)
	}
	h := meta.Endpoints["docker"].Host
	if h == "" {
		return "", fmt.Errorf("docker context %q names no docker host", name)
	}
	return h, nil
}

// startGuard listens on a socket of its own, in a folder only this user
// reads, in front of upstream.
func startGuard(upstream string, pol policy) (*guard, error) {
	// the user's runtime folder where there is one: no other user makes
	// files there, and no tmp cleaner empties it under a running magpie
	dir, err := os.MkdirTemp(os.Getenv("XDG_RUNTIME_DIR"), "mctr-")
	if err != nil {
		if dir, err = os.MkdirTemp("", "mctr-"); err != nil {
			return nil, err
		}
	}
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("magpie's guard in front of docker: %w", err)
	}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", upstream)
		},
		DisableCompression: true,
	}
	g := &guard{upstream: upstream, pol: pol, sock: sock, dir: dir, client: &http.Client{Transport: tr, Timeout: 30 * time.Second}}
	g.rp = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = "http", "docker"
			pr.Out.Host = "docker"
		},
		Transport:     tr,
		FlushInterval: -1, // a wait's or a stream's answer as it comes
	}
	srv := &http.Server{Handler: g, ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return g, nil
}

// apiVersion is the API version a docker CLI puts before a path.
var apiVersion = lazyre.New(`^/v([0-9]+)(?:\.([0-9]+))?/`)

// minAPI is the oldest API version the guard passes on: below 1.24 the
// daemon takes a HostConfig on a container's start, which would make one
// the guard let be made privileged after all. Docker 20.10's CLI speaks
// 1.41.
const minAPI = 40

// maxBody is the most of a request's body the guard reads to judge it.
const maxBody = 1 << 20

func (g *guard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body []byte
	if r.Body != nil {
		b, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil || len(b) > maxBody {
			deny(w, "a request's body too large to judge")
			return
		}
		body = b
		r.Body = io.NopCloser(bytes.NewReader(b))
		r.ContentLength = int64(len(b))
	}
	if why := g.refusal(r, body); why != "" {
		deny(w, why)
		return
	}
	if strings.EqualFold(r.Header.Get("Upgrade"), "tcp") || strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade") {
		g.hijack(w, r, body)
		return
	}
	g.rp.ServeHTTP(w, r)
}

// deny answers as the daemon does a request it refuses, so the docker CLI
// prints why.
func deny(w http.ResponseWriter, why string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	b, _ := json.Marshal(map[string]string{"message": "magpie's guard in front of docker refused it: " + why})
	_, _ = w.Write(b)
}

// hijack carries an attach or an exec's start, whose connection the daemon
// takes over (101): the request is sent on as it came, and its answer;
// past a 101 the two connections are joined, each way closed on its own
// (a run's input ends before its output). Any other answer ends the
// connection, so nothing after it goes unjudged.
func (g *guard) hijack(w http.ResponseWriter, r *http.Request, body []byte) {
	up, err := net.Dial("unix", g.upstream)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer up.Close()
	out := r.Clone(r.Context())
	out.URL = &url.URL{Path: r.URL.Path, RawQuery: r.URL.RawQuery}
	out.Host = "docker"
	out.RequestURI = ""
	// the body is sent on at its known length, never chunked (as it came,
	// or as Go writes a POST whose Body isn't NoBody at length 0): the
	// daemon takes the connection over without reading to a chunked end,
	// so "0\r\n\r\n" would reach the run as its input
	out.TransferEncoding = nil
	out.ContentLength = int64(len(body))
	out.Body = http.NoBody
	if len(body) > 0 {
		out.Body = io.NopCloser(bytes.NewReader(body))
	}
	if err := out.Write(up); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	ubr := bufio.NewReader(up)
	res, err := http.ReadResponse(ubr, out)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "no hijack", http.StatusInternalServerError)
		return
	}
	c, brw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer c.Close()
	if res.StatusCode != http.StatusSwitchingProtocols {
		res.Close = true
		_ = res.Write(c)
		return
	}
	if err := res.Write(c); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, brw); halfClose(up); done <- struct{}{} }()
	go func() { _, _ = io.Copy(c, ubr); halfClose(c); done <- struct{}{} }()
	<-done
	<-done
}

func halfClose(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

// refusal is why the guard turns r away, "" when it lets it through.
func (g *guard) refusal(r *http.Request, body []byte) string {
	p := r.URL.Path
	if r.URL.RawPath != "" || path.Clean("/"+p) != p {
		// judged as it is sent on: a path the daemon would read otherwise
		return "a path that isn't plain"
	}
	if v := apiVersion.FindStringSubmatch(p); v != nil {
		major, _ := strconv.Atoi(v[1])
		minor, _ := strconv.Atoi(v[2])
		if major != 1 || minor < minAPI {
			return "an API version older than 1." + strconv.Itoa(minAPI)
		}
		p = p[len(v[0])-1:]
	}
	m := r.Method
	switch {
	case (m == http.MethodGet || m == http.MethodHead) && p == "/_ping",
		m == http.MethodGet && (p == "/version" || p == "/info"):
		return ""
	case m == http.MethodGet && p == "/containers/json":
		return listRefusal(r.URL.Query().Get("filters"))
	case m == http.MethodPost && p == "/containers/create":
		return g.createRefusal(r.URL.Query().Get("name"), body)
	case strings.HasPrefix(p, "/containers/"):
		id, op, _ := strings.Cut(strings.TrimPrefix(p, "/containers/"), "/")
		ok := map[string]string{"json": http.MethodGet, "start": http.MethodPost, "stop": http.MethodPost,
			"wait": http.MethodPost, "attach": http.MethodPost, "resize": http.MethodPost, "kill": http.MethodPost,
			"exec": http.MethodPost, "": http.MethodDelete}
		if want, known := ok[op]; !known || want != m {
			return fmt.Sprintf("%s %s is nothing magpie does with a container", m, p)
		}
		if op == "json" && id != "" && id == selfID() {
			// magpie's own container, its mounts read (dood.go)
			return ""
		}
		if why := g.ours(r.Context(), id); why != "" {
			return why
		}
		if op == "exec" {
			var b struct{ Privileged bool }
			if json.Unmarshal(body, &b) != nil || b.Privileged {
				return "a privileged exec"
			}
		} else if !emptyBody(body) {
			// an old daemon takes a start's body as the container's
			// settings
			return "a body on " + op
		}
		return ""
	case strings.HasPrefix(p, "/exec/"):
		id, op, _ := strings.Cut(strings.TrimPrefix(p, "/exec/"), "/")
		if !(m == http.MethodPost && (op == "start" || op == "resize") || m == http.MethodGet && op == "json") {
			return fmt.Sprintf("%s %s is nothing magpie does with an exec", m, p)
		}
		var b map[string]json.RawMessage
		if !emptyBody(body) && json.Unmarshal(body, &b) != nil {
			return "an exec's start that doesn't read"
		}
		for k := range b {
			if k != "Detach" && k != "Tty" && k != "ConsoleSize" {
				return "an exec's start with " + k
			}
		}
		return g.execOurs(r.Context(), id)
	case m == http.MethodPost && p == "/networks/create":
		return g.networkRefusal(body)
	case (m == http.MethodGet || m == http.MethodDelete) && strings.HasPrefix(p, "/networks/"):
		if !g.networkName(strings.TrimPrefix(p, "/networks/")) {
			return "a network that isn't one of the containers'"
		}
		return ""
	case m == http.MethodGet && strings.HasPrefix(p, "/images/") && strings.HasSuffix(p, "/json"):
		if g.pol.image == "" || strings.TrimSuffix(strings.TrimPrefix(p, "/images/"), "/json") != g.pol.image {
			return "an image that isn't the containers'"
		}
		return ""
	}
	return fmt.Sprintf("%s %s is nothing magpie does with docker", m, p)
}

// listRefusal: a list of containers is of the accounts' only, by name
// (docker reads a name filter as a pattern: no character of one's).
func listRefusal(filters string) string {
	var f map[string]map[string]bool
	if json.Unmarshal([]byte(filters), &f) != nil || len(f["name"]) == 0 {
		return "a list of containers that isn't of the accounts'"
	}
	for n := range f["name"] {
		if !strings.HasPrefix(n, Prefix()) || !plainName.MatchString(n) {
			return "a list of containers that isn't of the accounts'"
		}
	}
	return ""
}

var (
	plainName  = lazyre.New(`^[A-Za-z0-9_-]+$`)
	hexID      = lazyre.New(`^[0-9a-f]{12,64}$`)
	objectName = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	accountNet = lazyre.New(`^-[0-9a-f]{16}$`)
	accountKey = lazyre.New(`^[0-9a-f]{16}$`)
	// a sign-in's container's name past the prefix (signInName)
	signInRest = lazyre.New(`^signin-[0-9]+-[0-9a-f]{8}$`)
)

// ours is why the container id (a name or an id) isn't one of the
// accounts' or a sign-in's, "" when it is: named <brand>-claude-<key> and
// labelled that account's, or <brand>-claude-signin-… and labelled a
// sign-in. A name of the accounts' that docker doesn't know is let
// through (docker answers it has none).
func (g *guard) ours(ctx context.Context, id string) string {
	if !objectName.MatchString(id) {
		return "a container that isn't one of the accounts'"
	}
	if !strings.HasPrefix(id, Prefix()) && !hexID.MatchString(id) {
		return "a container that isn't one of the accounts'"
	}
	var c struct {
		Name   string
		Config struct{ Labels map[string]string }
	}
	code, err := g.get(ctx, "/containers/"+id+"/json", &c)
	switch {
	case err != nil:
		return "the container couldn't be looked at: " + err.Error()
	case code == http.StatusNotFound && strings.HasPrefix(id, Prefix()):
		return ""
	case code != http.StatusOK:
		return fmt.Sprintf("the container couldn't be looked at (%d)", code)
	}
	if !accountsOwn(strings.TrimPrefix(c.Name, "/"), c.Config.Labels) {
		return "a container that isn't one of the accounts'"
	}
	return ""
}

// accountsOwn is whether a container of name and labels is an account's
// or a sign-in's.
func accountsOwn(name string, labels map[string]string) bool {
	if key := labels["magpie.claude.account"]; accountKey.MatchString(key) && name == Prefix()+key {
		return true
	}
	rest, ok := strings.CutPrefix(name, Prefix())
	return ok && signInRest.MatchString(rest) && labels["magpie.claude.signin"] == "1"
}

// execOurs is ours for the container an exec runs in.
func (g *guard) execOurs(ctx context.Context, id string) string {
	if !hexID.MatchString(id) {
		return "an exec that isn't magpie's"
	}
	var e struct{ ContainerID string }
	code, err := g.get(ctx, "/exec/"+id+"/json", &e)
	if err != nil || code != http.StatusOK || !hexID.MatchString(e.ContainerID) {
		return "an exec that isn't magpie's"
	}
	return g.ours(ctx, e.ContainerID)
}

// get asks the daemon itself for p, its JSON read into v.
func (g *guard) get(ctx context.Context, p string, v any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+p, nil)
	if err != nil {
		return 0, err
	}
	res, err := g.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return res.StatusCode, nil
	}
	return res.StatusCode, json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(v)
}

// networkName is whether n is one of the containers' networks: an
// account's or the sign-ins'.
func (g *guard) networkName(n string) bool {
	if g.pol.network == "" {
		return false
	}
	rest, ok := strings.CutPrefix(n, g.pol.network)
	return ok && (accountNet.MatchString(rest) || rest == "-signin")
}

// networkRefusal: a network made is one of the containers', internal (no
// way out but magpie's proxy), a plain bridge with no option but the one
// that keeps its containers apart.
func (g *guard) networkRefusal(body []byte) string {
	var n struct {
		Name       string
		Driver     string
		Internal   bool
		Ingress    bool
		ConfigFrom any
		Options    map[string]string
		IPAM       struct {
			Driver string
			Config []json.RawMessage
		}
	}
	if json.Unmarshal(body, &n) != nil || !g.networkName(n.Name) {
		return "a network that isn't one of the containers'"
	}
	if !n.Internal || n.Ingress || n.ConfigFrom != nil || (n.Driver != "" && n.Driver != "bridge") {
		return "a network with a way out of its own"
	}
	if len(n.IPAM.Config) > 0 || (n.IPAM.Driver != "" && n.IPAM.Driver != "default") {
		// its gateway is where magpie's proxy and callback listen: one
		// docker picks from its own pools, never an address of the LAN's
		return "a network's addresses chosen"
	}
	for k := range n.Options {
		if k != "com.docker.network.bridge.enable_icc" {
			return "a network option " + k
		}
	}
	return ""
}

// hostConfigOK are HostConfig's fields a container may set (to anything
// but their zero); every other one set is refused: --privileged, a host
// network, pid, ipc or uts, an added capability or device, a port
// published, another container's volumes, a cgroup, sysctls...
var hostConfigOK = map[string]bool{
	"Binds": true, "NetworkMode": true, "CapDrop": true, "SecurityOpt": true, "ReadonlyRootfs": true,
	"Tmpfs": true, "Memory": true, "MemorySwap": true, "NanoCpus": true, "PidsLimit": true, "Init": true,
	"RestartPolicy": true, "AutoRemove": true, "ExtraHosts": true, "ConsoleSize": true, "LogConfig": true,
	"IpcMode": true, "CgroupnsMode": true, "MemorySwappiness": true,
}

// createRefusal judges a container made: its name and label an account's
// (or a sign-in's), the image, the network, and its HostConfig.
func (g *guard) createRefusal(name string, body []byte) string {
	if g.pol.image == "" {
		return "no container is made through this guard"
	}
	var c struct {
		Image            string
		Labels           map[string]string
		HostConfig       map[string]json.RawMessage
		NetworkingConfig struct{ EndpointsConfig map[string]json.RawMessage }
	}
	if err := json.Unmarshal(body, &c); err != nil {
		return "a container's settings that don't read"
	}
	if !accountsOwn(name, c.Labels) {
		return "a container that isn't named and labelled as an account's"
	}
	key, signIn := strings.TrimPrefix(name, Prefix()), strings.HasPrefix(name, Prefix()+"signin-")
	if c.Image != g.pol.image {
		return fmt.Sprintf("image %q isn't the containers' (%s)", c.Image, g.pol.image)
	}
	wantNet := g.pol.network + "-" + key
	if signIn {
		wantNet = g.pol.network + "-signin"
	}
	for k, v := range c.HostConfig {
		if !hostConfigOK[k] && !unset(k, v) {
			return "HostConfig." + k + " set"
		}
	}
	var h struct {
		LogConfig struct {
			Type   string
			Config map[string]string
		}
		Binds        []string
		NetworkMode  string
		CapDrop      []string
		SecurityOpt  []string
		ExtraHosts   []string
		IpcMode      string
		CgroupnsMode string
	}
	if hc, err := json.Marshal(c.HostConfig); err != nil || json.Unmarshal(hc, &h) != nil {
		return "a container's settings that don't read"
	}
	switch h.LogConfig.Type {
	case "", "json-file", "local", "none":
	default:
		// the daemon sends such a log from this computer's network,
		// around the container's
		return "log driver " + h.LogConfig.Type
	}
	for k := range h.LogConfig.Config {
		if k != "max-size" && k != "max-file" {
			return "log option " + k
		}
	}
	if h.NetworkMode != wantNet {
		return fmt.Sprintf("network %q isn't the container's own (%s)", h.NetworkMode, wantNet)
	}
	for n := range c.NetworkingConfig.EndpointsConfig {
		if n != wantNet {
			return fmt.Sprintf("network %q isn't the container's own (%s)", n, wantNet)
		}
	}
	if (h.IpcMode != "" && h.IpcMode != "private" && h.IpcMode != "none") || (h.CgroupnsMode != "" && h.CgroupnsMode != "private") {
		return "an ipc or cgroup namespace shared"
	}
	if !hasFold(h.CapDrop, "ALL") {
		return "capabilities not all dropped"
	}
	for _, o := range h.SecurityOpt {
		switch strings.ReplaceAll(o, "=", ":") {
		case "no-new-privileges", "no-new-privileges:true":
		default:
			return "security option " + o
		}
	}
	for _, e := range h.ExtraHosts {
		if !strings.HasPrefix(e, "host.docker.internal:") {
			return "extra host " + e
		}
	}
	for _, b := range h.Binds {
		if why := bindRefusal(b, key, signIn); why != "" {
			return why
		}
	}
	return ""
}

// bindRefusal judges a mount (host:container[:mode]): only the account's
// config folder and run folder (a sign-in's own folder), and the tools
// read-only.
func bindRefusal(b, key string, signIn bool) string {
	parts := strings.Split(b, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return "a mount " + b
	}
	src, mode := parts[0], ""
	if len(parts) == 3 {
		mode = parts[2]
	}
	if src != filepath.Clean(src) || !filepath.IsAbs(src) {
		return "a mount of " + src
	}
	switch {
	case src == ToolsDir():
		if mode != "ro" {
			return "the tools mounted writable"
		}
		return ""
	case !signIn && (src == filepath.Join(AccountsDir(), key) || src == filepath.Join(runsDir(), key)):
		return ""
	case signIn && filepath.Dir(src) == AccountsDir() && strings.HasPrefix(filepath.Base(src), "signin-"):
		return ""
	}
	return "a mount of " + src + ", none of the account's own folders"
}

func hasFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

// emptyAsNone are the HostConfig fields an empty list or object leaves as
// none, as the docker CLI sends them. Not MaskedPaths or ReadonlyPaths: an
// empty one there masks nothing (--security-opt systempaths=unconfined).
var emptyAsNone = map[string]bool{
	"Dns": true, "DnsOptions": true, "DnsSearch": true, "BlkioWeightDevice": true, "BlkioDeviceReadBps": true,
	"BlkioDeviceWriteBps": true, "BlkioDeviceReadIOps": true, "BlkioDeviceWriteIOps": true, "Devices": true,
	"Ulimits": true, "PortBindings": true, "DeviceRequests": true, "DeviceCgroupRules": true, "Links": true,
	"VolumesFrom": true, "CapAdd": true, "GroupAdd": true, "Sysctls": true, "StorageOpt": true,
}

// unset is whether HostConfig's field k is left as the daemon's default:
// null, false, 0 or "", or an empty list or object where that is none
// (emptyAsNone).
func unset(k string, v json.RawMessage) bool {
	switch strings.TrimSpace(string(v)) {
	case "null", "false", "0", `""`:
		return true
	case "[]", "{}":
		return emptyAsNone[k]
	}
	return false
}

// emptyBody is whether a request's body says nothing.
func emptyBody(b []byte) bool {
	switch strings.TrimSpace(string(b)) {
	case "", "{}", "null":
		return true
	}
	return false
}
