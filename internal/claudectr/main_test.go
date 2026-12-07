package claudectr

import (
	"os"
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
	testenv.Main(m)
}
