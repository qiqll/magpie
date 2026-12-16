package provider

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/claudectr"
	"github.com/yetone/magpie/internal/netproxy"
	"github.com/yetone/magpie/internal/testenv"
)

// hostClaudeNotRun is this machine's Claude Code as a fake that leaves a
// mark when run, and the mark's path: an account in its container is never
// asked of it.
func hostClaudeNotRun(t *testing.T, home string) string {
	t.Helper()
	exe, mark := filepath.Join(home, "claude"), filepath.Join(home, "host-claude-ran")
	testenv.Program(t, exe, "#!/bin/sh\ntouch '"+mark+"'\necho '{\"loggedIn\": true, \"where\": \"host\"}'\n")
	claudeExecutable = func() string { return exe }
	return mark
}

// ctrStatusAsked is a lapse's ask in a container: what it was asked with.
type ctrStatusAsked struct {
	mu    sync.Mutex
	dir   string
	proxy string
	wait  time.Duration
	n     int
}

// fakeCtrStatus stands in for the gateway's run in the account's
// container: it gives out and err, and keeps what it was asked with.
func fakeCtrStatus(t *testing.T, out string, err error) *ctrStatusAsked {
	t.Helper()
	asked := &ctrStatusAsked{}
	was := claudeCtrAuthStatus
	ClaudeAuthStatusInCtrVia(func(ctx context.Context, configDir string, wait time.Duration) ([]byte, error) {
		asked.mu.Lock()
		defer asked.mu.Unlock()
		asked.dir, asked.proxy, asked.wait = configDir, netproxy.Choice(ctx), wait
		asked.n++
		return []byte(out), err
	})
	t.Cleanup(func() { claudeCtrAuthStatus = was })
	return asked
}

// exitErr is a real *exec.ExitError with code.
func exitErr(t *testing.T, code string) error {
	t.Helper()
	err := exec.Command("sh", "-c", "exit "+code).Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("no exit error: %v", err)
	}
	return err
}

// ctrLapse logs the lapse of dir@example.com, whose own folder Claude Code
// emptied, with its container on, and gives the log.
func ctrLapse(t *testing.T, home string) *syncBuffer {
	t.Helper()
	l := savedLogin{Agent: "claude", User: "dir@example.com", Lapsed: claudeAuthLapse}
	writeFile(t, filepath.Join(claudeAccountDir(l.User), ".credentials.json"), map[string]any{"claudeAiOauth": map[string]any{"accessToken": "", "refreshToken": ""}})
	buf := signInLog(t)
	claudeDirLogged("", l)()
	return buf
}

// An account whose runs are in its own container has a lapse's auth status
// asked of the Claude Code in that container, as its runs are, through the
// account's own proxy: never this machine's Claude Code (T-371).
func TestClaudeLapseAuthStatusInItsContainer(t *testing.T) {
	home := claudeHome(t)
	mark := hostClaudeNotRun(t, home)
	ctrContainers(t, `{"enabled": true, "accounts": {"dir@example.com": {"enabled": true}}}`)
	const proxy = "http://10.0.0.9:3128"
	if err := store(file{Providers: []Provider{{ID: "claude", AccountProxies: map[string]string{"dir@example.com": proxy}}}}); err != nil {
		t.Fatal(err)
	}
	asked := fakeCtrStatus(t, "{\n  \"loggedIn\": false,\n  \"where\": \"container\",\n  \"accessToken\": \"sk-ant-oat01-ctrsecretctrsecret\"\n}\n", exitErr(t, "1"))
	buf := ctrLapse(t, home)
	logSays(t, buf,
		"sign-in: claude account dir@example.com credentials at lapse: ",
		`sign-in: claude account dir@example.com auth status at lapse (exit 1): "{ \"loggedIn\": false, \"where\": \"container\", (a line left out: it may hold a secret) }"`,
	)
	asked.mu.Lock()
	defer asked.mu.Unlock()
	if asked.n != 1 || asked.dir != claudeAccountDir("dir@example.com") || asked.proxy != proxy || asked.wait != claudeLapseStatusWait {
		t.Errorf("asked %d times, in %q through %q, given %s", asked.n, asked.dir, asked.proxy, asked.wait)
	}
	if strings.Contains(buf.String(), "ctrsecret") {
		t.Fatalf("the log holds a token:\n%s", buf)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("this machine's Claude Code was asked for an account in its container")
	}
}

// A container that isn't up, a containers file that can't be read, or no
// gateway here to run the containers, is said as unknown with why, and
// this machine's Claude Code is never asked instead; a proxy's user and
// password in the reason stay out of the log.
func TestClaudeLapseAuthStatusContainerNotUp(t *testing.T) {
	cases := []struct {
		name, config string
		hook         bool
		err          error
		want         string
	}{
		{"container not up", `{"enabled": true, "accounts": {"dir@example.com": {"enabled": true}}}`, true,
			errors.New("its container isn't up: docker: Cannot connect to the Docker daemon"),
			`auth status at lapse: unknown (not asked in its container: "its container isn't up: docker: Cannot connect to the Docker daemon")`},
		{"proxy credentials in the reason", `{"enabled": true, "accounts": {"dir@example.com": {"enabled": true}}}`, true,
			errors.New("proxy http://alice:hunter22@10.0.0.9:3128 refused"),
			"auth status at lapse: unknown (not asked in its container: (left out: it may hold the sign-in's code))"},
		{"no answer", `{"enabled": true, "accounts": {"dir@example.com": {"enabled": true}}}`, true,
			errors.New("no answer in 5s"), `auth status at lapse: unknown (not asked in its container: "no answer in 5s")`},
		{"nothing runs the containers", `{"enabled": true, "accounts": {"dir@example.com": {"enabled": true}}}`, false, nil,
			"auth status at lapse: unknown (not asked: it runs in its container, and nothing here runs the containers)"},
		{"file unreadable", `{"enabled": tru`, true, nil, "auth status at lapse: unknown (not asked: where its runs go is unknown: "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := claudeHome(t)
			mark := hostClaudeNotRun(t, home)
			ctrContainers(t, c.config)
			if c.hook {
				fakeCtrStatus(t, "", c.err)
			} else {
				was := claudeCtrAuthStatus
				claudeCtrAuthStatus = nil
				t.Cleanup(func() { claudeCtrAuthStatus = was })
			}
			buf := ctrLapse(t, home)
			logSays(t, buf, "sign-in: claude account dir@example.com "+c.want)
			endReadsOut(t, "after the lapse")
			if strings.Contains(buf.String(), "hunter22") || strings.Contains(buf.String(), "\"where\": \"host\"") {
				t.Fatalf("the log:\n%s", buf)
			}
			if _, err := os.Stat(mark); err == nil {
				t.Fatal("this machine's Claude Code was asked instead")
			}
		})
	}
}

// An account with no container of its own, the containers on for others,
// is asked of this machine's Claude Code as before.
func TestClaudeLapseAuthStatusNoContainerOnHost(t *testing.T) {
	home := claudeHome(t)
	mark := hostClaudeNotRun(t, home)
	ctrContainers(t, `{"enabled": true, "accounts": {"other@example.com": {"enabled": true}}}`)
	asked := fakeCtrStatus(t, "", nil)
	buf := ctrLapse(t, home)
	logSays(t, buf, `sign-in: claude account dir@example.com auth status at lapse (exit 0): "{\"loggedIn\": true, \"where\": \"host\"}"`)
	if _, err := os.Stat(mark); err != nil {
		t.Fatal("this machine's Claude Code wasn't asked")
	}
	asked.mu.Lock()
	defer asked.mu.Unlock()
	if asked.n != 0 {
		t.Fatal("a container was asked for an account with none")
	}
}

// On a host that runs no containers, an account the file runs in its
// container is still asked there (its runs are refused, Ensure says why),
// never of this machine's Claude Code (T-371 review M1).
func TestClaudeLapseAuthStatusContainerOnAnyHost(t *testing.T) {
	home := claudeHome(t)
	mark := hostClaudeNotRun(t, home)
	ctrContainers(t, `{"enabled": true, "accounts": {"dir@example.com": {"enabled": true}}}`)
	was := claudectr.HostOK
	claudectr.HostOK = false
	t.Cleanup(func() { claudectr.HostOK = was })
	fakeCtrStatus(t, "", errors.New("claude-ctr: containers run on a Linux host only"))
	buf := ctrLapse(t, home)
	logSays(t, buf, `auth status at lapse: unknown (not asked in its container: "claude-ctr: containers run on a Linux host only")`)
	endReadsOut(t, "after the lapse")
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("this machine's Claude Code was asked for an account in its container")
	}
}

// A container still being made past the lapse's bound is said as such, and
// the log's ask ends at the bound, not when the container does.
func TestClaudeLapseAuthStatusContainerSlow(t *testing.T) {
	home := claudeHome(t)
	hostClaudeNotRun(t, home)
	ctrContainers(t, `{"enabled": true, "accounts": {"dir@example.com": {"enabled": true}}}`)
	wasWait := claudeLapseCtrWait
	claudeLapseCtrWait = 50 * time.Millisecond
	release := make(chan struct{})
	wasHook := claudeCtrAuthStatus
	ClaudeAuthStatusInCtrVia(func(context.Context, string, time.Duration) ([]byte, error) {
		<-release // making the container ignores ctx, as Ensure's lock does
		return nil, errors.New("too late")
	})
	t.Cleanup(func() { close(release); claudeLapseCtrWait, claudeCtrAuthStatus = wasWait, wasHook })
	buf := ctrLapse(t, home)
	logSays(t, buf, "auth status at lapse: unknown (no answer in its container in 50ms: it was still being made or started)")
	endReadsOut(t, "after the lapse")
}
