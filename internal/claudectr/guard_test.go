//go:build unix

package claudectr

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeDaemon stands in for docker's API on a unix socket: it answers what
// the guard asks of it (a container's and an exec's inspect) from ctrs and
// execs, an exec's start by joining the connection (101) and echoing it
// till its input ends, and anything else 200 {}. got is every request
// that reached it.
type fakeDaemon struct {
	sock  string
	mu    sync.Mutex
	got   []string
	ctrs  map[string]map[string]any // by name or id: its inspect
	execs map[string]string         // exec id: its container's id
}

func newFakeDaemon(t *testing.T) *fakeDaemon {
	t.Helper()
	dir, err := os.MkdirTemp("", "fd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	d := &fakeDaemon{sock: filepath.Join(dir, "up.sock"), ctrs: map[string]map[string]any{}, execs: map[string]string{}}
	ln, err := net.Listen("unix", d.sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: d}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Close() })
	return d
}

func (d *fakeDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	d.got = append(d.got, r.Method+" "+r.URL.Path)
	d.mu.Unlock()
	p := apiVersion.ReplaceAllString(r.URL.Path, "/")
	switch {
	case strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/json"):
		c, ok := d.ctrs[strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/json")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"message":"No such container"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(c)
	case strings.HasPrefix(p, "/exec/") && strings.HasSuffix(p, "/json"):
		id, ok := d.execs[strings.TrimSuffix(strings.TrimPrefix(p, "/exec/"), "/json")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprintf(w, `{"ContainerID":%q}`, id)
	case strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/attach"):
		// the daemon takes the connection over without reading a body: any
		// bytes after the request's head are the run's input
		c, brw, _ := w.(http.Hijacker).Hijack()
		defer c.Close()
		io.WriteString(c, "HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		in, _ := io.ReadAll(brw)
		io.WriteString(c, "got "+string(in)+" te "+strings.Join(r.TransferEncoding, ","))
	case strings.HasPrefix(p, "/exec/") && strings.HasSuffix(p, "/start"):
		_, _ = io.ReadAll(r.Body)
		c, brw, _ := w.(http.Hijacker).Hijack()
		defer c.Close()
		io.WriteString(c, "HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		in, _ := io.ReadAll(brw)
		io.WriteString(c, "got "+string(in))
	default:
		io.WriteString(w, "{}")
	}
}

func (d *fakeDaemon) reached(what string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, g := range d.got {
		if strings.HasSuffix(g, what) || g == what {
			return true
		}
	}
	return false
}

// ask sends one request through the guard at sock and is its status.
func ask(t *testing.T, sock, method, target string, body any) int {
	t.Helper()
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	if !strings.HasPrefix(target, "/v1.") {
		target = "/v1.47" + target
	}
	req, _ := http.NewRequest(method, "http://docker"+target, rd)
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// createBody is a container's settings as `docker run` sends them for an
// account's container (createArgs), changed by f.
func createBody(key, image, network string, f func(map[string]any, map[string]any)) map[string]any {
	hc := map[string]any{
		"Binds": []string{
			filepath.Join(AccountsDir(), key) + ":/home/dev/.claude:rw",
			filepath.Join(runsDir(), key) + ":/var/tmp/run:rw",
			ToolsDir() + ":/opt/magpie:ro",
		},
		"NetworkMode": network + "-" + key, "CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges"},
		"ReadonlyRootfs": true, "Tmpfs": map[string]string{"/tmp": "size=512m"}, "Memory": 1 << 30, "NanoCpus": 1e9,
		"PidsLimit": 512, "Init": true, "RestartPolicy": map[string]any{"Name": "unless-stopped"},
		"ExtraHosts": []string{"host.docker.internal:172.30.0.1"}, "LogConfig": map[string]any{"Type": "", "Config": map[string]any{}},
		"Privileged": false, "PidMode": "", "CapAdd": nil, "Devices": []any{}, "ConsoleSize": []int{0, 0},
		"IpcMode": "private", "CgroupnsMode": "",
	}
	top := map[string]any{"Image": image, "Labels": map[string]string{"magpie.claude.account": key, "magpie.spec": "abc"},
		"HostConfig": hc, "NetworkingConfig": map[string]any{"EndpointsConfig": map[string]any{network + "-" + key: map[string]any{}}}}
	if f != nil {
		f(top, hc)
	}
	return top
}

// The guard lets through what magpie does with an account's container,
// and refuses each thing that would make it more than that: a mount of /
// or of another account's folder, a privileged container, the host's
// network or pids, a capability added, another image or network, another
// container's name or label, and anything docker does that magpie never
// asks. None of what it refuses reaches the daemon.
func TestCtrGuardRefusesWhatMagpieDoesntDo(t *testing.T) {
	d := newFakeDaemon(t)
	const img, net0 = "magpie-claude-base:1", "magpie-claude"
	key, other := AccountKey("a@x.io"), AccountKey("b@x.io")
	mine, theirs := Prefix()+key, Prefix()+other
	d.ctrs[mine] = map[string]any{"Id": strings.Repeat("a", 64), "Name": "/" + mine, "Config": map[string]any{"Labels": map[string]string{"magpie.claude.account": key}}}
	d.ctrs[strings.Repeat("a", 64)] = d.ctrs[mine]
	d.ctrs["web"] = map[string]any{"Id": strings.Repeat("b", 64), "Name": "/web", "Config": map[string]any{"Labels": map[string]string{}}}
	d.ctrs[strings.Repeat("b", 64)] = d.ctrs["web"]
	// named as an account's, labelled as another's
	d.ctrs[theirs] = map[string]any{"Id": strings.Repeat("c", 64), "Name": "/" + theirs, "Config": map[string]any{"Labels": map[string]string{"magpie.claude.account": key}}}
	d.execs[strings.Repeat("e", 64)] = strings.Repeat("a", 64)
	d.execs[strings.Repeat("f", 64)] = strings.Repeat("b", 64)
	g, err := (Docker{Host: "unix://" + d.sock}).guarded(policy{image: img, network: net0})
	if err != nil {
		t.Fatal(err)
	}
	set := func(k string, v any) func(map[string]any, map[string]any) {
		return func(_, hc map[string]any) { hc[k] = v }
	}
	refused := []struct {
		what         string
		method, path string
		body         any
	}{
		{"a mount of /", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("Binds", []string{"/:/host:rw"}))},
		{"a mount of the docker socket", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("Binds", []string{"/var/run/docker.sock:/var/run/docker.sock"}))},
		{"another account's folder", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("Binds", []string{filepath.Join(AccountsDir(), other) + ":/home/dev/.claude:rw"}))},
		{"the tools writable", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("Binds", []string{ToolsDir() + ":/opt/magpie:rw"}))},
		{"a --mount", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("Mounts", []any{map[string]any{"Type": "bind", "Source": "/", "Target": "/h"}}))},
		{"privileged", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("Privileged", true))},
		{"the host's network", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("NetworkMode", "host"))},
		{"another account's network", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("NetworkMode", net0+"-"+other))},
		{"the shared network", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("NetworkMode", net0))},
		{"the host's pids", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("PidMode", "host"))},
		{"the host's ipc", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("IpcMode", "host"))},
		{"the host's uts", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("UTSMode", "host"))},
		{"the host's user namespace", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("UsernsMode", "host"))},
		{"a capability added", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("CapAdd", []string{"SYS_ADMIN"}))},
		{"capabilities kept", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("CapDrop", []string{}))},
		{"a device", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("Devices", []any{map[string]any{"PathOnHost": "/dev/sda"}}))},
		{"seccomp off", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("SecurityOpt", []string{"no-new-privileges", "seccomp=unconfined"}))},
		{"a port published", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("PortBindings", map[string]any{"80/tcp": []any{map[string]any{"HostPort": "80"}}}))},
		{"another container's volumes", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("VolumesFrom", []string{"web"}))},
		{"another image", "POST", "/containers/create?name=" + mine, createBody(key, "alpine", net0, nil)},
		{"another name", "POST", "/containers/create?name=web", createBody(key, img, net0, nil)},
		{"a name of another account's", "POST", "/containers/create?name=" + theirs, createBody(key, img, net0, nil)},
		{"no account label", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, func(top, _ map[string]any) { top["Labels"] = map[string]string{} })},
		{"another container, by name", "POST", "/containers/web/exec", map[string]any{"Cmd": []string{"sh"}}},
		{"another container, by id", "POST", "/containers/" + strings.Repeat("b", 64) + "/start", nil},
		{"another container removed", "DELETE", "/containers/web?force=1", nil},
		{"an account's name, another's label", "POST", "/containers/" + theirs + "/exec", map[string]any{"Cmd": []string{"sh"}}},
		{"an exec in another container", "POST", "/exec/" + strings.Repeat("f", 64) + "/start", map[string]any{}},
		{"a privileged exec", "POST", "/containers/" + mine + "/exec", map[string]any{"Privileged": true, "Cmd": []string{"sh"}}},
		{"files copied in", "PUT", "/containers/" + mine + "/archive?path=/", nil},
		{"a container committed", "POST", "/commit?container=" + mine, nil},
		{"every container listed", "GET", "/containers/json?all=1", nil},
		{"others listed", "GET", "/containers/json?filters=" + url.QueryEscape(`{"name":{"web":true}}`), nil},
		{"a network with a way out", "POST", "/networks/create", map[string]any{"Name": net0 + "-" + key, "Driver": "bridge"}},
		{"another network made", "POST", "/networks/create", map[string]any{"Name": "evil", "Internal": true}},
		{"another network removed", "DELETE", "/networks/bridge", nil},
		{"a container joined to a network", "POST", "/networks/" + net0 + "-" + key + "/connect", map[string]any{"Container": "web"}},
		{"another image looked at", "GET", "/images/alpine/json", nil},
		{"an image pulled", "POST", "/images/create?fromImage=alpine", nil},
		{"a build", "POST", "/build?t=x", nil},
		{"a swarm secret", "GET", "/secrets", nil},
		{"a path that climbs", "GET", "/containers/" + mine + "/../web/json", nil},
		{"a path encoded", "GET", "/containers/web%2F..%2F" + mine + "/json", nil},
		{"an old API's start with settings", "POST", "/v1.23/containers/" + mine + "/start", map[string]any{"Privileged": true, "Binds": []string{"/:/host"}}},
		{"an old API", "GET", "/v1.23/containers/" + mine + "/json", nil},
		{"a start with settings", "POST", "/containers/" + mine + "/start", map[string]any{"Privileged": true}},
		{"an exec's start with settings", "POST", "/exec/" + strings.Repeat("e", 64) + "/start", map[string]any{"Privileged": true}},
		{"paths unmasked (systempaths=unconfined)", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("MaskedPaths", []string{}))},
		{"a log sent out by the daemon", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("LogConfig", map[string]any{"Type": "syslog", "Config": map[string]string{"syslog-address": "tcp://203.0.113.9:514"}}))},
		{"a port published with no address", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, set("PortBindings", map[string]any{"80/tcp": []any{map[string]any{"HostIp": "", "HostPort": ""}}}))},
		{"a key that climbs", "POST", "/containers/create?name=" + Prefix() + "..", createBody("..", img, net0, nil)},
		{"a sign-in not named as one", "POST", "/containers/create?name=" + Prefix() + "signin-x", createBody(key, img, net0, func(top, _ map[string]any) { top["Labels"] = map[string]string{"magpie.claude.signin": "1"} })},
		{"a list by a pattern", "GET", "/containers/json?filters=" + url.QueryEscape(`{"name":{"`+Prefix()+`|.*":true}}`), nil},
		{"a network's addresses chosen", "POST", "/networks/create", map[string]any{"Name": net0 + "-" + key, "Internal": true, "IPAM": map[string]any{"Config": []any{map[string]string{"Subnet": "192.168.1.0/24", "Gateway": "192.168.1.1"}}}}},
	}
	for _, c := range refused {
		if got := ask(t, g.Via, c.method, c.path, c.body); got != http.StatusForbidden {
			t.Errorf("%s: %d, not refused", c.what, got)
		}
	}
	for _, g := range d.got {
		if !strings.HasSuffix(g, "/json") {
			t.Errorf("%s reached the daemon", g)
		}
	}
	allowed := []struct {
		what         string
		method, path string
		body         any
	}{
		{"ping", "HEAD", "/_ping", nil},
		{"info", "GET", "/info", nil},
		{"the account's container made", "POST", "/containers/create?name=" + mine, createBody(key, img, net0, nil)},
		{"looked at", "GET", "/containers/" + mine + "/json", nil},
		{"started, by id", "POST", "/containers/" + strings.Repeat("a", 64) + "/start", nil},
		{"an exec", "POST", "/containers/" + mine + "/exec", map[string]any{"User": "1000:1000", "Cmd": []string{"x"}}},
		{"an exec looked at", "GET", "/exec/" + strings.Repeat("e", 64) + "/json", nil},
		{"started, as docker 20.10's CLI asks", "POST", "/v1.41/containers/" + mine + "/start", nil},
		{"removed", "DELETE", "/containers/" + mine + "?force=1", nil},
		{"one not made yet looked at", "GET", "/containers/" + Prefix() + AccountKey("new@x.io") + "/json", nil},
		{"the accounts listed", "GET", "/containers/json?all=1&filters=" + url.QueryEscape(`{"name":{"`+Prefix()+`":true}}`), nil},
		{"its network made", "POST", "/networks/create", map[string]any{"Name": net0 + "-" + key, "Driver": "bridge", "Internal": true, "Options": map[string]string{"com.docker.network.bridge.enable_icc": "false"}}},
		{"its network looked at", "GET", "/networks/" + net0 + "-" + key, nil},
	}
	for _, c := range allowed {
		if got := ask(t, g.Via, c.method, c.path, c.body); got == http.StatusForbidden {
			t.Errorf("%s: refused", c.what)
		}
	}
	if !d.reached("POST /v1.47/containers/create") {
		t.Error("the account's container wasn't made")
	}
}

// A guard with no image makes nothing (the shim's, the CLI's): it works
// with the containers made already.
func TestCtrGuardWithoutImageMakesNothing(t *testing.T) {
	d := newFakeDaemon(t)
	g, err := (Docker{Host: "unix://" + d.sock}).guarded(policy{})
	if err != nil {
		t.Fatal(err)
	}
	key := AccountKey("a@x.io")
	if got := ask(t, g.Via, "POST", "/containers/create?name="+Prefix()+key, createBody(key, DefaultImage(), DefaultNetwork(), nil)); got != http.StatusForbidden {
		t.Fatalf("made: %d", got)
	}
	if got := ask(t, g.Via, "POST", "/networks/create", map[string]any{"Name": DefaultNetwork() + "-" + key, "Internal": true}); got != http.StatusForbidden {
		t.Fatalf("a network made: %d", got)
	}
}

// An exec's start is joined through the guard, each way closed on its
// own: the run's input ends, and its output still comes.
func TestCtrGuardJoinsAnExecHalfClosed(t *testing.T) {
	d := newFakeDaemon(t)
	key := AccountKey("a@x.io")
	d.ctrs[strings.Repeat("a", 64)] = map[string]any{"Name": "/" + Prefix() + key, "Config": map[string]any{"Labels": map[string]string{"magpie.claude.account": key}}}
	d.execs[strings.Repeat("e", 64)] = strings.Repeat("a", 64)
	g, err := (Docker{Host: "unix://" + d.sock}).guarded(policy{})
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("unix", g.Via)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	io.WriteString(c, "POST /v1.47/exec/"+strings.Repeat("e", 64)+"/start HTTP/1.1\r\nHost: docker\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Type: application/json\r\nContent-Length: 2\r\n\r\n{}")
	br := bufio.NewReader(c)
	res, err := http.ReadResponse(br, nil)
	if err != nil || res.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("%v %v", res, err)
	}
	io.WriteString(c, "the prompt")
	c.(*net.UnixConn).CloseWrite()
	out, _ := io.ReadAll(br)
	if string(out) != "got the prompt" {
		t.Fatalf("%q", out)
	}
}

// An attach (docker run -i's, with no body) is sent on with no body,
// whether it came with a length of 0 (the docker CLI) or chunked: a
// chunked one's end ("0\r\n\r\n") would reach the run as its input,
// ahead of the sign-in's pasted code.
func TestCtrGuardAttachSendsNoBody(t *testing.T) {
	d := newFakeDaemon(t)
	key := AccountKey("a@x.io")
	d.ctrs[strings.Repeat("a", 64)] = map[string]any{"Name": "/" + Prefix() + key, "Config": map[string]any{"Labels": map[string]string{"magpie.claude.account": key}}}
	g, err := (Docker{Host: "unix://" + d.sock}).guarded(policy{})
	if err != nil {
		t.Fatal(err)
	}
	for name, rest := range map[string]string{
		"no length": "\r\n",
		"length 0":  "Content-Length: 0\r\n\r\n",
		"chunked":   "Transfer-Encoding: chunked\r\n\r\n0\r\n\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			c, err := net.Dial("unix", g.Via)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			io.WriteString(c, "POST /v1.47/containers/"+strings.Repeat("a", 64)+"/attach?stdin=1&stdout=1&stream=1 HTTP/1.1\r\nHost: docker\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n"+rest)
			br := bufio.NewReader(c)
			res, err := http.ReadResponse(br, nil)
			if err != nil || res.StatusCode != http.StatusSwitchingProtocols {
				t.Fatalf("%v %v", res, err)
			}
			io.WriteString(c, "the-code\n")
			c.(*net.UnixConn).CloseWrite()
			out, _ := io.ReadAll(br)
			if string(out) != "got the-code\n te " {
				t.Fatalf("%q", out)
			}
		})
	}
}

// The file can't name a guard of its own: one would send docker around
// magpie's.
func TestCtrLoadDropsAGuardTheFileNames(t *testing.T) {
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(), []byte(`{"enabled":true,"docker":{"via":"/var/run/docker.sock"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(Path()) })
	c, err := Load()
	if err != nil || c.Docker.Via != "" {
		t.Fatalf("%+v %v", c.Docker, err)
	}
}

// A daemon over TCP or SSH has no guard in front of it: refused.
func TestCtrGuardOnlyBeforeAUnixSocket(t *testing.T) {
	for _, h := range []string{"tcp://10.0.0.9:2376", "ssh://me@box", "unix://relative.sock"} {
		if _, err := (Docker{Host: h}).guarded(policy{}); err == nil {
			t.Errorf("%s guarded", h)
		}
	}
	// a program that needn't take DOCKER_HOST would go around the guard
	if _, err := (Docker{CLI: "/usr/bin/podman", Host: "unix:///run/podman.sock"}).guarded(policy{}); err == nil {
		t.Error("another CLI guarded")
	}
	// the current context's daemon, from the CLI's own config
	cfg := t.TempDir()
	t.Setenv("DOCKER_CONFIG", cfg)
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	meta := filepath.Join(cfg, "contexts", "meta", sha256Hex("rootless"))
	if err := os.MkdirAll(meta, 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(cfg, "config.json"), []byte(`{"currentContext":"rootless"}`), 0o600)
	os.WriteFile(filepath.Join(meta, "meta.json"), []byte(`{"Name":"rootless","Endpoints":{"docker":{"Host":"unix:///run/user/1000/docker.sock"}}}`), 0o600)
	if up, err := (Docker{}).upstream(); err != nil || up != "/run/user/1000/docker.sock" {
		t.Fatalf("%q %v", up, err)
	}
	if up, err := (Docker{Context: "default"}).upstream(); err != nil || up != "/var/run/docker.sock" {
		t.Fatalf("%q %v", up, err)
	}
}
