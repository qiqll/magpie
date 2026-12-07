package claudecode

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// LatestFor names another system's build (a Linux container's, from a
// Mac), and InstallTo keeps it, checked, as dir/claude; a build that
// isn't the manifest's leaves nothing there.
func TestLatestForAndInstallTo(t *testing.T) {
	platform, err := Platform("linux", runtime.GOARCH, false)
	if err != nil {
		t.Skip(err)
	}
	const body = "#!/bin/sh\necho 2.1.287 '(Claude Code)'\n"
	served := body
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			fmt.Fprint(w, "2.1.287")
		case "/2.1.287/manifest.json":
			fmt.Fprint(w, manifest(platform, body))
		case "/2.1.287/" + platform + "/claude":
			fmt.Fprint(w, served)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := Base
	Base = srv.URL
	t.Cleanup(func() { Base = old })
	r, err := LatestFor(context.Background(), "linux", runtime.GOARCH, false)
	if err != nil || r.Platform != platform {
		t.Fatalf("%+v %v", r, err)
	}
	dir := filepath.Join(t.TempDir(), "2.1.287")
	p, err := InstallTo(context.Background(), r, dir, nil)
	if err != nil || p != filepath.Join(dir, "claude") {
		t.Fatalf("%s %v", p, err)
	}
	if b, _ := os.ReadFile(p); string(b) != body {
		t.Fatalf("kept %q", b)
	}
	served = "<html>no</html>"
	other := filepath.Join(t.TempDir(), "x")
	if _, err := InstallTo(context.Background(), r, other, nil); err == nil {
		t.Fatal("a build that isn't the manifest's was kept")
	}
	if ents, _ := os.ReadDir(other); len(ents) != 0 {
		t.Fatalf("left %v", ents)
	}
}
