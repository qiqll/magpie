package plugin

import (
	"testing"

	"github.com/yetone/magpie/internal/netproxy"
)

// An area's account whose IP is taken back gives the host nowhere to go,
// as a gone saved proxy does, never its own path on a closed port.
func TestForHostIPTakenBackGoesNowhere(t *testing.T) {
	if got := forHost(netproxy.IPTakenBack); got != netproxy.DeadProxy {
		t.Fatalf("forHost(IPTakenBack) = %q, want %q", got, netproxy.DeadProxy)
	}
}
