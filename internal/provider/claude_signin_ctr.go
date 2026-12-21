package provider

// A new Claude account's sign-in in a one-off container (claudectr), when
// claude-containers.json is on: `claude auth login` and the `auth status`
// after it run in a container made as an account's is, the sign-in's folder
// mounted as its config folder, through the login shim (`magpie
// claude-ctr-login`). The file's signIn says so, and so does leaving it
// unset on a host that runs the containers (claudectr.NewSignIn). The
// page's link opens nothing there, so the page shows a code to paste, typed
// into the run's input as on this machine. claudeSignInCtr's branches in
// claude_signin.go are each marked "flyingfish: claudectr".

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yetone/magpie/internal/claudectr"
	"github.com/yetone/magpie/internal/proc"
)

// claudeSignInCtr is a sign-in's container; err, when set, is the
// sign-in's error: a container that can't be had is never this machine's
// Claude Code instead.
type claudeSignInCtr struct {
	spec *claudectr.LoginSpec
	err  error
	// prepared has docker checked and the network made once, as the
	// sign-in's first command is
	prepared sync.Once
}

// ctrLoginShim is the login shim's executable, magpie's own when ""; a var
// for tests.
var ctrLoginShim = ""

// ctrSignInCLI is the Claude Code a sign-in runs in a container, ok false
// when sign-ins run on this machine. A claude-containers.json that can't be
// read is the sign-in's error: where it runs is unknown.
//
// user is the account signed in to again: its accounts.<email> entry, if
// the file has one, gives the sign-in container the settings its own has.
// env are the ones a sign-in of an account not known yet names (its time
// zone and language, from the page): the same the entry gets once it is
// signed in.
func ctrSignInCLI(user string, env map[string]string) (claudeCLI, bool) {
	c, err := claudectr.Load()
	if err != nil {
		return claudeCLI{ctr: &claudeSignInCtr{err: err}}, true
	}
	over := claudectr.Spec{Env: env}
	if user != "" {
		if k, ok := c.ExactEntry(user); ok {
			// its entry's own settings (not defaults merged in: a uid the
			// file doesn't name is rootless's own 0)
			over = c.Accounts[k]
			over.Enabled = nil
		}
	}
	l, err := claudectr.NewSignIn(c, over)
	if err != nil {
		return claudeCLI{ctr: &claudeSignInCtr{err: err}}, true
	}
	if l == nil {
		return claudeCLI{}, false
	}
	return claudeCLI{ctr: &claudeSignInCtr{spec: l}}, true
}

// command runs Claude Code with args in the sign-in's container, through
// the login shim; a canceled sign-in sends the shim SIGTERM, which removes
// the container.
func (s *claudeSignInCtr) command(ctx context.Context, args ...string) *exec.Cmd {
	s.prepared.Do(func() {
		if s.err != nil {
			return
		}
		pctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		s.err = s.spec.Prepare(pctx)
	})
	exe := ctrLoginShim
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			exe = os.Args[0]
		}
	}
	cmd := proc.CommandContext(ctx, exe, append([]string{claudectr.LoginCommand, "--"}, args...)...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	if s.err != nil {
		// Start fails with it
		cmd.Err = s.err
	}
	return cmd
}

// env is env with the login shim told the container.
func (s *claudeSignInCtr) env(env []string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(e string) bool { return strings.HasPrefix(e, claudectr.LoginEnv+"=") })
	if s.spec == nil {
		return env
	}
	return append(env, s.spec.EnvValue())
}

// ctrSignInLinux is whether this is a Linux host; a var for tests.
var ctrSignInLinux = runtime.GOOS == "linux"

// ctrSignInProxiedIn is claudectr's, a var for tests.
var ctrSignInProxiedIn = claudectr.ProxiedIn

// proxied is env told the proxy choice names as the container reaches it
// (claudectr.Proxied).
func (s *claudeSignInCtr) proxied(choice string, env []string) ([]string, error) {
	if s.err != nil {
		return nil, s.err
	}
	at, gw := "", s.spec.Gateway
	if ctrSignInLinux && gw != "" && s.spec.NetNS.Rootless() {
		// rootless docker's gateway is in RootlessKit's namespace, where
		// magpie's proxy is made
		out, err := ctrSignInProxiedIn(choice, env, true, gw, s.spec.NetNS)
		if err != nil {
			return nil, err
		}
		return out, claudectr.OpenProxy(s.spec.NetNS, gw, out)
	}
	if ctrSignInLinux && gw != "" && claudectr.LocalAddr(gw) {
		at = gw
	}
	out, err := claudectr.Proxied(choice, env, ctrSignInLinux, at)
	if err != nil {
		return nil, err
	}
	if ctrSignInLinux {
		// let through the fence of the sign-ins' network
		if err := claudectr.OpenProxy(s.spec.NetNS, gw, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}
