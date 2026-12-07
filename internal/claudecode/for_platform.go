package claudecode

import (
	"context"
	"os"
	"path/filepath"
)

// LatestFor is Latest's release for another machine's system: a Linux
// container's on a Mac or a Linux host (claudectr).
func LatestFor(ctx context.Context, goos, goarch string, musl bool) (Release, error) {
	return latest(ctx, goos, goarch, musl)
}

// InstallTo downloads r as dir/claude, checked as Install checks it,
// and is its path. What was there is kept until the new one is whole.
func InstallTo(ctx context.Context, r Release, dir string, progress func(done int64)) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	exe := filepath.Join(dir, "claude")
	tmp := exe + ".part"
	if err := download(ctx, r, tmp, progress); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, exe); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return exe, nil
}
