//go:build unix

package claudectr

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// markConfig, in the container, marks dir's .claude.json as MarkConfig
// says, every other key kept and its numbers as written. A file that
// can't be read or parsed (Claude Code halfway through writing it) or is
// a link is left as it is, an error; none there is made.
func markConfig(dir string, keys []string) error {
	profile := filepath.Join(dir, ".claude.json")
	m := map[string]any{}
	b, err := readNoLink(profile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	default:
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		if err := d.Decode(&m); err != nil || m == nil {
			return fmt.Errorf("%s can't be read: %v", profile, err)
		}
	}
	changed := false
	if done, _ := m["hasCompletedOnboarding"].(bool); !done {
		m["hasCompletedOnboarding"] = true
		changed = true
	}
	projects, ok := m["projects"].(map[string]any)
	if !ok {
		if _, there := m["projects"]; there {
			return fmt.Errorf("%s has projects that aren't an object", profile)
		}
		projects = map[string]any{}
	}
	for _, k := range keys {
		if k == "" {
			continue
		}
		p, ok := projects[k].(map[string]any)
		if !ok {
			p = map[string]any{}
		}
		if t, _ := p["hasTrustDialogAccepted"].(bool); t {
			continue
		}
		p["hasTrustDialogAccepted"] = true
		projects[k] = p
		m["projects"] = projects
		changed = true
	}
	if !changed {
		return nil
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return replaceFile(profile, append(out, '\n'))
}

// readNoLink is os.ReadFile of path, refused when path is a link.
func readNoLink(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("%s is a link", path)
		}
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a file", path)
	}
	var buf bytes.Buffer
	_, err = buf.ReadFrom(f)
	return buf.Bytes(), err
}

// replaceFile writes b to path through a file of its own renamed over it:
// a link at path is replaced, never written through.
func replaceFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".claude.json.magpie-*")
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(f.Name(), 0o600)
	}
	if werr == nil {
		werr = os.Rename(f.Name(), path)
	}
	if werr != nil {
		_ = os.Remove(f.Name())
	}
	return werr
}

// dropSession, in the container, removes session sid from each project
// folder of dirs: its file, the folder of its own beside it, and its
// passing files in Claude Code's temp folder for that project.
func dropSession(sid string, dirs []string) error {
	if !sessionIDOK(sid) {
		return fmt.Errorf("bad session id %q", sid)
	}
	tmpRoot := os.Getenv("CLAUDE_CODE_TMPDIR")
	if tmpRoot == "" {
		tmpRoot = "/tmp"
	}
	for _, dir := range dirs {
		_ = os.Remove(filepath.Join(dir, sid+".jsonl"))
		_ = os.RemoveAll(filepath.Join(dir, sid))
		_ = os.RemoveAll(filepath.Join(tmpRoot, fmt.Sprintf("claude-%d", os.Getuid()), filepath.Base(dir), sid))
	}
	return nil
}
