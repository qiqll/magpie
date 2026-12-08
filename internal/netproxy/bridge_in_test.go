package netproxy

import (
	"net"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A bridge in another namespace is made with the lock let go: its helper
// takes seconds, and a SOCKS bridge for any other caller (Bridge) waits
// on nothing of it. Two calls for one namespace still share one bridge.
func TestBridgeInMadeOutsideTheLock(t *testing.T) {
	release, started := make(chan struct{}), make(chan struct{}, 4)
	made := 0
	slow := func(host string) (net.Listener, error) {
		made++
		started <- struct{}{}
		<-release
		return net.Listen("tcp", net.JoinHostPort(host, "0"))
	}
	ns := "net:[" + t.Name() + "]"
	t.Cleanup(func() {
		bridgesMu.Lock()
		for k := range bridges {
			if strings.HasSuffix(k, "\x00"+ns) {
				delete(bridges, k)
			}
		}
		bridgesMu.Unlock()
	})
	got := make(chan string, 1)
	go func() {
		a, err := BridgeIn(nil, "127.0.0.1", ns, slow)
		if err != nil {
			t.Error(err)
		}
		got <- a
	}()
	<-started
	socks, _ := url.Parse("socks5://127.0.0.1:9")
	t.Cleanup(func() { bridgesMu.Lock(); delete(bridges, socks.String()); bridgesMu.Unlock() })
	done := make(chan error, 1)
	go func() { _, err := Bridge(socks); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("a SOCKS bridge waited on another namespace's helper")
	}
	close(release)
	a := <-got
	if again, err := BridgeIn(nil, "127.0.0.1", ns, slow); err != nil || again != a || made != 1 {
		t.Fatalf("again %s %v, made %d: want the one bridge", again, err, made)
	}
}
