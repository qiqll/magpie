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

func wrapper([]string) int {
	fmt.Fprintln(os.Stderr, RunCommand+": runs in a Linux container only")
	return 125
}
