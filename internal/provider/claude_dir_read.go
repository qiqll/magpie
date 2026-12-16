package provider

// A saved Claude account's config directory (claude-accounts/<key>) is
// written by the Claude Code that runs in it, which for an account in a
// container (claudectr) is code this machine doesn't run: what it leaves
// there, a link included, is read by magpie on the host. So every file
// there is read inside the account's own folder (os.Root: no path, a
// link's included, leads out of it) and never through a link of its own
// name, which is refused as a file that can't be read: unknown, the last
// good read kept (readKeepingGood) or the saved login left as it is
// (syncClaudeDir). Claude Code itself writes its files in place or by a
// rename, never as links, so a non-container account reads as before.
//
// What the host wrote there for a container account (the onboarding and
// trust marks in .claude.json) is written in the container instead
// (claudeDirInCtr; the gateway's ctrMark), where a link leads nowhere of
// this machine's.

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/claudectr"
	"github.com/yetone/magpie/internal/filememo"
)

// errClaudeDirLink is a file in a saved account's folder that is a link.
var errClaudeDirLink = errors.New("a link, not read")

// claudeSavedPart splits path, a file in a saved account's folder (or a
// sign-in's being made), into that folder and the file's place in it; ok
// is false for any other path.
func claudeSavedPart(path string) (folder, rel string, ok bool) {
	root := filepath.Clean(claudeDirsRoot())
	r, err := filepath.Rel(root, filepath.Clean(path))
	if err != nil || r == "." || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", "", false
	}
	key, rest, found := strings.Cut(r, string(filepath.Separator))
	if !found || rest == "" {
		return "", "", false
	}
	return filepath.Join(root, key), rest, true
}

// openClaudeSaved opens rel in a saved account's folder: inside it alone,
// never through a link of rel's own name, and a regular file only.
func openClaudeSaved(folder, rel string) (*os.File, error) {
	if fi, err := os.Lstat(folder); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("%s: %w", folder, errClaudeDirLink)
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	before, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if before.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s: %w", filepath.Join(folder, rel), errClaudeDirLink)
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	// the name was swapped for a link between the two looks: Root kept
	// it inside the folder, and it is still not what was looked at
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() || !os.SameFile(before, fi) {
		f.Close()
		return nil, fmt.Errorf("%s: %w", filepath.Join(folder, rel), errClaudeDirLink)
	}
	return f, nil
}

// readClaudeFile is readAccountFile for a Claude Code file, read inside
// its saved account's folder when it is in one (openClaudeSaved).
func readClaudeFile(path string) ([]byte, error) {
	if discoveryOff() {
		return nil, errAccountDiscoveryOff
	}
	return readClaudeState(path)
}

// readClaudeState is os.ReadFile for a Claude Code file magpie reads
// whatever discovery says (its own marks, a plan's name), read inside its
// saved account's folder when it is in one (openClaudeSaved).
func readClaudeState(path string) ([]byte, error) {
	folder, rel, ok := claudeSavedPart(path)
	if !ok {
		return os.ReadFile(path)
	}
	f, err := openClaudeSaved(folder, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// savedReads are the last parse of each saved account's file read through
// readKeepingGood, by the size and time the file had: unchanged, it is not
// read again (filememo does as much for the other files).
var savedReads sync.Map // goodKey → savedRead

// savedSettled is how old a file's time is before it alone tells a later
// write.
const savedSettled = 2 * time.Second

type savedRead struct {
	fi os.FileInfo
	v  any
}

// readSavedKeepingGood is readKeepingGood for a file in a saved account's
// folder (openClaudeSaved): a link, or a file that doesn't parse now, is
// what it said last; a file gone is gone.
func readSavedKeepingGood[T any](kind, path, folder, rel string, parse func([]byte) (T, error)) (T, bool) {
	var zero T
	k := goodKey{kind, path}
	v, err := func() (T, error) {
		f, err := openClaudeSaved(folder, rel)
		if err != nil {
			return zero, err
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			return zero, err
		}
		// a file written within the last moments may have changed at the
		// same size and time: read again until its time is past that
		if s, ok := savedReads.Load(k); ok && time.Since(fi.ModTime()) > savedSettled {
			if was := s.(savedRead); was.fi.Size() == fi.Size() && was.fi.ModTime().Equal(fi.ModTime()) && os.SameFile(was.fi, fi) {
				return was.v.(T), nil
			}
		}
		b, err := io.ReadAll(f)
		if err != nil {
			return zero, err
		}
		v, err := parse(b)
		if err != nil {
			return zero, err
		}
		savedReads.Store(k, savedRead{fi, v})
		return v, nil
	}()
	if err == nil {
		goodReads.Store(k, v)
		return v, true
	}
	if errors.Is(err, fs.ErrNotExist) {
		goodReads.Delete(k)
		savedReads.Delete(k)
		return zero, false
	}
	if g, ok := goodReads.Load(k); ok {
		return g.(T), true
	}
	return zero, false
}

// claudeDirInCtr is whether the saved account whose config directory is
// dir runs in a container here (claudectr), so the host writes nothing in
// it. A claude-containers.json that can't be read is unknown, and counts
// as one: every run of such an account is refused until it is fixed
// (claudeCtrFor), and nothing is lost by a mark not written.
func claudeDirInCtr(dir string) bool {
	if !claudectr.HostOK || dir == "" {
		return false
	}
	c, err := claudectr.Load()
	if err != nil {
		return true
	}
	_, _, on := c.For(dir)
	return on
}

// ErrClaudeDirInCtr is a write in the folder of an account that runs in a
// container, which the host leaves to the container (claudeDirInCtr).
var ErrClaudeDirInCtr = errors.New("the account runs in its container: written there, not by this machine")

// ClaudeAccountFolder splits path, in a saved Claude account's config
// folder, into that folder and its place there; ok is false for a path in
// none. The gateway removes a session there inside the folder alone.
func ClaudeAccountFolder(path string) (folder, rel string, ok bool) {
	return claudeSavedPart(path)
}

// ReadClaudeAccountFile is os.ReadFile of path, read inside its saved
// Claude account's folder and never through a link of its own name when
// it is in one (openClaudeSaved): the gateway's reads of a session there.
func ReadClaudeAccountFile(path string) ([]byte, error) {
	return readClaudeState(path)
}

// StatClaudeAccountFile is os.Stat of path, inside its saved account's
// folder when it is in one, a link refused.
func StatClaudeAccountFile(path string) (os.FileInfo, error) {
	folder, rel, ok := claudeSavedPart(path)
	if !ok {
		return os.Stat(path)
	}
	f, err := openClaudeSaved(folder, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

// WriteClaudeAccountFile writes b to path, mode 0600, its folder made: in
// a saved account's folder, inside it (os.Root) through a file of its own
// renamed over path, so a link at path, or on the way to it, never has
// the bytes written where it leads. Elsewhere, writePrivate.
func WriteClaudeAccountFile(path string, b []byte) error {
	folder, rel, ok := claudeSavedPart(path)
	if !ok {
		return writePrivate(path, b)
	}
	if old, err := readClaudeState(path); err == nil && bytes.Equal(old, b) {
		return nil // the file has these bytes: nothing moves (#6289)
	}
	defer filememo.Forget()
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	if fi, err := os.Lstat(folder); err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("%s: %w", folder, errClaudeDirLink)
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	if d := filepath.Dir(rel); d != "." {
		if err := root.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	tmp := filepath.Join(filepath.Dir(rel), "."+filepath.Base(rel)+".magpie-"+randomSuffix())
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = root.Rename(tmp, rel)
	}
	if werr != nil {
		_ = root.Remove(tmp)
	}
	return werr
}

// randomSuffix names a file being written.
func randomSuffix() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
