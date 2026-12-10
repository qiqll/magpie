package claudectr

import (
	"context"
	"debug/elf"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/yetone/magpie/internal/brand"
	"github.com/yetone/magpie/internal/claudecode"
)

// UpdateTools puts the newest Claude Code for Linux (held at
// claudecode.Highest: a tools folder over it steps back, as newestClaude
// takes Highest from then), and magpie at
// version as a Linux build (magpieLinux; this magpie on a Linux host
// when ""), in the tools folder, and keeps two versions of each.
func UpdateTools(ctx context.Context, version, magpieLinux string, progress func(done int64)) (claude string, err error) {
	if !versionName.MatchString(version) {
		return "", fmt.Errorf("magpie's version %q can't name a tools folder", version)
	}
	if magpieLinux == "" {
		if runtime.GOOS != "linux" {
			return "", fmt.Errorf("this magpie is %s's: give a Linux build of magpie %s (--magpie <file>)", runtime.GOOS, version)
		}
		if magpieLinux, err = os.Executable(); err != nil {
			return "", err
		}
	}
	if err := copyHelper(magpieLinux, filepath.Join(ToolsDir(), "bin", version)); err != nil {
		return "", err
	}
	r, err := claudecode.LatestFor(ctx, "linux", runtime.GOARCH, false)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(ToolsDir(), "claude", r.Version)
	if _, err := os.Stat(filepath.Join(dir, "claude")); err != nil {
		if _, err := claudecode.InstallTo(ctx, r, dir, progress); err != nil {
			return "", err
		}
	}
	keepNewest(filepath.Join(ToolsDir(), "claude"), 2, claudecode.Better)
	keepNewest(filepath.Join(ToolsDir(), "bin"), 2, newerVersion, version)
	return r.Version, nil
}

// copyHelper copies a Linux magpie into dir, by brand's name, through a
// temp file: a container may be running the one there.
func copyHelper(from, dir string) error {
	f, err := os.Open(from)
	if err != nil {
		return err
	}
	defer f.Close()
	e, err := elf.NewFile(f)
	if err != nil || e.OSABI != elf.ELFOSABI_NONE && e.OSABI != elf.ELFOSABI_LINUX {
		return fmt.Errorf("%s is not a Linux build of magpie", from)
	}
	if want := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[runtime.GOARCH]; e.Machine != want {
		return fmt.Errorf("%s is built for %s, not this machine's containers (%s)", from, e.Machine, runtime.GOARCH)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	to := filepath.Join(dir, brand.Name())
	tmp, err := os.CreateTemp(dir, ".part-*")
	if err != nil {
		return err
	}
	_, err = io.Copy(tmp, f)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o755)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), to)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// keepNewest removes all but the n newest version folders in dir, by
// newer, and never one of keep.
func keepNewest(dir string, n int, newer func(a, b string) bool, keep ...string) {
	ents, _ := os.ReadDir(dir)
	var vs []string
	for _, e := range ents {
		if e.IsDir() && versionName.MatchString(e.Name()) {
			vs = append(vs, e.Name())
		}
	}
	slices.SortFunc(vs, func(a, b string) int {
		if newer(a, b) {
			return -1
		}
		if newer(b, a) {
			return 1
		}
		return 0
	})
	for i, v := range vs {
		if i >= n && !slices.Contains(keep, v) {
			_ = os.RemoveAll(filepath.Join(dir, v))
		}
	}
}
