//go:build !linux

package claudectr

import "os"

// bridgeHere is whether interface name here is a bridge, by the sysfs
// file Linux keeps. The containers run on Linux alone (HostOK); this is
// for the systems the tests build on.
func bridgeHere(name string) bool {
	_, err := os.Stat("/sys/class/net/" + name + "/bridge")
	return err == nil
}
