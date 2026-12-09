package claudectr

import (
	"context"
	"os"
	"slices"
	"sync"
	"testing"

	"github.com/yetone/magpie/internal/testenv"
)

// TestMain runs the shim and the wrapper when a test starts this binary
// as one of them, as magpie does: the fake docker runs the wrapper on this
// machine, standing in for the container.
func TestMain(m *testing.M) {
	if ok, code := Main(os.Args[1:]); ok {
		os.Exit(code)
	}
	// this computer's firewall is never changed by a test: each fence's
	// op is noted (fenced), and fence_test.go puts the rules in a table
	// of its own
	Firewall = noteFirewall
	testenv.Main(m)
}

// realFirewall is magpie's Firewall, for the ctrreal tests.
var realFirewall = Firewall

// fenceOps are the ops the tests' Firewall was asked, and the error it
// answers with (nil: done).
var fenceOps struct {
	sync.Mutex
	ops  []FenceOp
	nses []NetNS
	err  error
}

func noteFirewall(_ context.Context, ns NetNS, op FenceOp) error {
	fenceOps.Lock()
	defer fenceOps.Unlock()
	op.Allow = slices.Clone(op.Allow)
	fenceOps.ops, fenceOps.nses = append(fenceOps.ops, op), append(fenceOps.nses, ns)
	return fenceOps.err
}

// fenced is what the tests' Firewall is asked from here on, its answer
// err; the fences known before are forgotten.
func fenced(t *testing.T, err error) func() ([]FenceOp, []NetNS) {
	t.Helper()
	fenceOps.Lock()
	fenceOps.ops, fenceOps.nses, fenceOps.err = nil, nil, err
	fenceOps.Unlock()
	fences.Lock()
	fences.by = nil
	fences.Unlock()
	t.Cleanup(func() {
		fenceOps.Lock()
		fenceOps.ops, fenceOps.nses, fenceOps.err = nil, nil, nil
		fenceOps.Unlock()
		fences.Lock()
		fences.by = nil
		fences.Unlock()
	})
	return func() ([]FenceOp, []NetNS) {
		fenceOps.Lock()
		defer fenceOps.Unlock()
		return slices.Clone(fenceOps.ops), slices.Clone(fenceOps.nses)
	}
}

// fenceAt has a fence up, by the tests' Firewall, for a network at gw in
// ns: what Ensure or Prepare has up before a run's proxy is made.
func fenceAt(t *testing.T, ns NetNS, gw string) func() ([]FenceOp, []NetNS) {
	t.Helper()
	ops := fenced(t, nil)
	if err := fenceNet(context.Background(), ns, gw, "br-0123456789ab", false); err != nil {
		t.Fatal(err)
	}
	return ops
}

// opened is whether an op of ops lets addr through.
func opened(ops []FenceOp, addr string) bool {
	return slices.ContainsFunc(ops, func(op FenceOp) bool { return op.Do == "up" && slices.Contains(op.Allow, addr) })
}

func mustOps(ops func() ([]FenceOp, []NetNS)) []FenceOp {
	o, _ := ops()
	return o
}
