// ctrhelper is the Linux magpie the ctrreal test puts in a container's
// tools folder: the wrapper alone, built in seconds.
package main

import (
	"fmt"
	"os"

	"github.com/yetone/magpie/internal/claudectr"
)

func main() {
	if ok, code := claudectr.Main(os.Args[1:]); ok {
		os.Exit(code)
	}
	fmt.Fprintln(os.Stderr, "ctrhelper: only", claudectr.RunCommand)
	os.Exit(2)
}
