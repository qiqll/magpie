package provider

import (
	"testing"

	"github.com/yetone/magpie/internal/claudectr"
)

// A sign-in's container on rootless docker has magpie's proxy made in
// RootlessKit's namespace, at its network's gateway address there.
func TestCtrSignInProxyInRootlessNamespace(t *testing.T) {
	ns := claudectr.NetNS{PID: 4242, ID: "net:[4026532999]"}
	wasLinux, wasIn := ctrSignInLinux, ctrSignInProxiedIn
	t.Cleanup(func() { ctrSignInLinux, ctrSignInProxiedIn = wasLinux, wasIn })
	ctrSignInLinux = true
	var at string
	var in claudectr.NetNS
	ctrSignInProxiedIn = func(choice string, env []string, linux bool, host string, got claudectr.NetNS) ([]string, error) {
		at, in = host, got
		return env, nil
	}
	s := &claudeSignInCtr{spec: &claudectr.LoginSpec{Gateway: "172.31.255.1", NetNS: ns}}
	if _, err := s.proxied("", []string{"PATH=/bin"}); err != nil {
		t.Fatal(err)
	}
	if at != "172.31.255.1" || in != ns {
		t.Fatalf("proxy on %q in %+v", at, in)
	}
}
