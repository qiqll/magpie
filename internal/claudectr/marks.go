package claudectr

// What magpie writes in a container account's config folder, it writes in
// the container (T-386): the mark that Claude Code's onboarding is done
// and the folders a run may work in (.claude.json), and the removal of a
// one-off run's session. That folder is the container's to write, and a
// link it left there, followed by this machine, would have this machine
// read or write whatever it names; in the container it names nothing of
// this machine's. Each is a `docker exec` of the wrapper (RunCommand
// --mark, --drop-session) as the container's user, like the idle sweep.

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

// MarkConfig has the container mark, in its account's .claude.json,
// Claude Code's onboarding done and each of keys (a folder as Claude Code
// keys it, the container's path) trusted. The container is running
// (Ensure).
func (t *Target) MarkConfig(ctx context.Context, keys ...string) error {
	args := []string{"exec", "--user", t.Spec.user(), t.Name, t.Helper, RunCommand, "--mark", t.Spec.ctrConfig(), "--"}
	_, err := t.Docker.out(ctx, append(args, keys...)...)
	return err
}

// DropSession has the container remove session sid from each of dirs,
// Claude Code's project folders in the account's config folder as this
// machine names them (mapped into the container). A folder outside that
// one is never named in.
func (t *Target) DropSession(ctx context.Context, sid string, dirs ...string) error {
	if !sessionIDOK(sid) {
		return fmt.Errorf("bad session id %q", sid)
	}
	args := []string{"exec", "--user", t.Spec.user(), t.Name, t.Helper, RunCommand, "--drop-session", sid, "--"}
	n := 0
	for _, d := range dirs {
		rel, err := filepath.Rel(t.ConfigDir, filepath.Clean(d))
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		args = append(args, t.Spec.ctrConfig()+"/"+filepath.ToSlash(rel))
		n++
	}
	if n == 0 {
		return nil
	}
	_, err := t.Docker.out(ctx, args...)
	return err
}

// sessionIDOK is a session id that names a file in a folder, no more.
func sessionIDOK(sid string) bool {
	return sid != "" && sid != "." && !strings.ContainsAny(sid, `/\`) && !strings.Contains(sid, "..")
}
