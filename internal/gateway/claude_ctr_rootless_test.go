package gateway

import (
	"context"
	"net"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/claudectr"
)

// On rootless docker the containers' network gateway is in RootlessKit's
// namespace, none of this computer's addresses: callback auto has the
// listener made there, on that address, and served by this gateway; a
// callback the file names is bound here as it says.
func TestCtrCallbackInRootlessNamespace(t *testing.T) {
	ns := claudectr.NetNS{PID: 4242, ID: "net:[4026532999]"}
	var asked []string
	wasListen, wasLocal := ctrListenIn, ctrLocalAddr
	ctrListenIn = func(got claudectr.NetNS) func(string) (net.Listener, error) {
		return func(host string) (net.Listener, error) {
			asked = append(asked, host+" "+got.ID)
			// the helper made it in the namespace; here, on loopback
			return net.Listen("tcp", "127.0.0.1:0")
		}
	}
	ctrLocalAddr = func(string) bool { return false }
	t.Cleanup(func() {
		ctrListenIn, ctrLocalAddr = wasListen, wasLocal
		ctrListeners.Lock()
		for k, srv := range ctrListeners.srv {
			_ = srv.Close()
			delete(ctrListeners.srv, k)
			delete(ctrListeners.m, k)
		}
		ctrListeners.Unlock()
	})
	base, err := ctrCallbackIn("auto", "172.31.255.1", ns)
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != "172.31.255.1 "+ns.ID {
		t.Fatalf("listened on %v, want the namespace's gateway", asked)
	}
	if !regexp.MustCompile(`^http://host\.docker\.internal:\d+$`).MatchString(base) {
		t.Fatalf("base %s", base)
	}
	if again, _ := ctrCallbackIn("auto", "172.31.255.1", ns); again != base || len(asked) != 1 {
		t.Fatalf("a second listener: %s, %s", base, again)
	}
	// another namespace (the daemon restarted) is another listener
	if other, _ := ctrCallbackIn("auto", "172.31.255.1", claudectr.NetNS{PID: 4343, ID: "net:[4026533000]"}); other == base {
		t.Fatal("a new namespace kept the old one's listener")
	}
	res, err := http.Post("http://127.0.0.1:"+strings.TrimPrefix(base, "http://host.docker.internal:")+claudeMCPPath+"nope", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("an unknown token: %d", res.StatusCode)
	}
	n := len(asked)
	explicit, err := ctrCallbackIn("127.0.0.1:0", "172.31.255.1", ns)
	if err != nil || !strings.HasPrefix(explicit, "http://127.0.0.1:") || len(asked) != n {
		t.Fatalf("the file's callback: %s %v, made in the namespace %v", explicit, err, asked[n:])
	}
}

// A run's proxy on rootless docker, with callback auto, listens in
// RootlessKit's namespace at the gateway address; with a callback the
// file names, at that address here, as before.
func TestCtrProxyInRootlessNamespace(t *testing.T) {
	tg, _ := ctrBox(t)
	ns := claudectr.NetNS{PID: 4242, ID: "net:[4026532999]"}
	wasLinux, wasLocal, wasIn, wasGW, wasNS, wasCB := ctrLinux, ctrLocalAddr, ctrProxiedIn, tg.Gateway, tg.NetNS, tg.Callback
	t.Cleanup(func() {
		ctrLinux, ctrLocalAddr, ctrProxiedIn, tg.Gateway, tg.NetNS, tg.Callback = wasLinux, wasLocal, wasIn, wasGW, wasNS, wasCB
	})
	ctrLinux, tg.Gateway, tg.NetNS = true, "172.31.255.1", ns
	// a rootful docker's bridge of the same address here is no matter
	ctrLocalAddr = func(string) bool { return true }
	var at string
	var in claudectr.NetNS
	ctrProxiedIn = func(choice string, env []string, linux bool, host string, got claudectr.NetNS) ([]string, error) {
		at, in = host, got
		return env, nil
	}
	binary := claudeCLI{path: tg.Claude, ctr: tg}
	if _, err := binary.proxied(context.Background(), []string{"PATH=/bin"}); err != nil {
		t.Fatal(err)
	}
	if at != "172.31.255.1" || in != ns {
		t.Fatalf("proxy on %q in %+v, want the gateway in RootlessKit's namespace", at, in)
	}
	at, tg.Callback = "", "http://127.0.0.1:4242"
	env, err := binary.proxied(context.Background(), []string{"PATH=/bin"})
	if err != nil {
		t.Fatal(err)
	}
	if at != "" || !strings.Contains(strings.Join(env, " "), "@host.docker.internal:") {
		t.Fatalf("the file's callback: proxy in the namespace %q, env %v", at, env)
	}
}

// The listener in RootlessKit's namespace is made with the lock let go:
// its helper takes seconds, and every run's ctrFor reads the listeners.
func TestCtrCallbackInNamespaceMadeOutsideTheLock(t *testing.T) {
	release, started := make(chan struct{}), make(chan struct{}, 1)
	wasListen := ctrListenIn
	ctrListenIn = func(claudectr.NetNS) func(string) (net.Listener, error) {
		return func(string) (net.Listener, error) {
			started <- struct{}{}
			<-release
			return net.Listen("tcp", "127.0.0.1:0")
		}
	}
	t.Cleanup(func() {
		ctrListenIn = wasListen
		ctrListeners.Lock()
		for k, srv := range ctrListeners.srv {
			_ = srv.Close()
			delete(ctrListeners.srv, k)
			delete(ctrListeners.m, k)
		}
		ctrListeners.Unlock()
	})
	first := make(chan struct{})
	go func() {
		defer close(first)
		_, _ = ctrCallbackIn("auto", "172.31.255.1", claudectr.NetNS{PID: 4242, ID: "net:[4026532999]"})
	}()
	<-started
	done := make(chan error, 1)
	go func() { _, err := ctrCallbackIn("127.0.0.1:0", "", claudectr.NetNS{}); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		close(release)
		<-first
		t.Fatal("another listener waited on the namespace's helper")
	}
	close(release)
	<-first
}
