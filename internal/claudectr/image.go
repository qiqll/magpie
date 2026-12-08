package claudectr

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"os"
	"strconv"
)

//go:embed Dockerfile
var dockerfile []byte

// dockerfileSum names DefaultImage's tag: a changed Dockerfile is a new
// image, and every container made again from it.
func dockerfileSum() string {
	sum := sha256.Sum256(dockerfile)
	return hex.EncodeToString(sum[:])[:12]
}

// BuildImage builds DefaultImage from the Dockerfile, for c's default
// user, its output to the caller's terminal.
func BuildImage(ctx context.Context, c Config) error {
	s := builtin().over(c.Defaults)
	if err := s.check(); err != nil {
		return err
	}
	cmd := c.Docker.rawCommand(ctx, "build", "-t", DefaultImage(),
		"--build-arg", "USER="+s.User, "--build-arg", "UID="+strconv.Itoa(*s.UID), "--build-arg", "GID="+strconv.Itoa(*s.GID),
		"-")
	cmd.Stdin = bytes.NewReader(dockerfile)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}
