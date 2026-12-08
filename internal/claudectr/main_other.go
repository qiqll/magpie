//go:build !unix

package claudectr

import (
	"fmt"
	"os"
)

func shim([]string) int {
	fmt.Fprintln(os.Stderr, ExecCommand+": Claude accounts run in containers on a Linux host only")
	return 125
}

func login([]string) int {
	fmt.Fprintln(os.Stderr, LoginCommand+": Claude accounts sign in in containers on a Linux host only")
	return 125
}

func wrapper([]string) int {
	fmt.Fprintln(os.Stderr, RunCommand+": runs in a Linux container only")
	return 125
}

// RunPID is 0: no run is in a container here.
func RunPID(string, string) int { return 0 }
