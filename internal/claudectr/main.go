package claudectr

// The internal commands: the shim on the host, the wrapper in a container
// (and ListenCommand and FenceCommand, in rootless docker's namespace).
const (
	ExecCommand = "claude-ctr-exec"
	RunCommand  = "claude-ctr-run"
)

// Main runs args when it is one of the internal commands, and says whether
// it was. Nothing of magpie's is read or started for them: they run for
// every Claude Code run in a container, and in the container itself.
func Main(args []string) (bool, int) {
	if len(args) == 0 {
		return false, 0
	}
	switch args[0] {
	case ExecCommand:
		defer CloseGuards()
		return true, shim(args[1:])
	case RunCommand:
		return true, wrapper(args[1:])
	case LoginCommand:
		defer CloseGuards()
		return true, login(args[1:])
	case ListenCommand:
		return true, listenHelper(args[1:])
	case FenceCommand:
		return true, fenceHelper(args[1:])
	}
	return false, 0
}
