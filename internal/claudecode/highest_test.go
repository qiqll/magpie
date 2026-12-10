package claudecode

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

// highestRelease serves latestV as downloads.claude.ai's latest, and
// Highest's manifest and build; it counts what each version is asked.
func highestRelease(t *testing.T, latestV string) (asked map[string]*atomic.Int32) {
	t.Helper()
	const body = "#!/bin/sh\necho 2.1.337 '(Claude Code)'\n"
	platform := thisPlatform(t)
	asked = map[string]*atomic.Int32{latestV: {}, Highest: {}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/latest":
			fmt.Fprint(w, latestV)
		case r.URL.Path == "/"+Highest+"/manifest.json":
			asked[Highest].Add(1)
			fmt.Fprint(w, manifest(platform, body))
		case r.URL.Path == "/"+Highest+"/"+platform+"/"+exeName(runtime.GOOS):
			fmt.Fprint(w, body)
		case strings.HasPrefix(r.URL.Path, "/"+latestV+"/"):
			asked[latestV].Add(1)
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	oldBase, oldKeep := Base, keep
	Base = srv.URL
	keep.own = func() string { return "" }
	keep.latest = func(ctx context.Context) (Release, error) {
		return latest(ctx, runtime.GOOS, runtime.GOARCH, false)
	}
	t.Cleanup(func() { Base, keep = oldBase, oldKeep })
	t.Cleanup(func() { _ = Remove() })
	t.Setenv("DISABLE_AUTOUPDATER", "")
	return asked
}

// A latest past Highest is never what magpie downloads: Latest (and
// LatestFor, the containers') names Highest, and its build, instead.
func TestLatestIsHeldAtHighest(t *testing.T) {
	for _, v := range []string{"2.1.339", "2.2.0", "3.0.1"} {
		asked := highestRelease(t, v)
		r, err := Latest(context.Background())
		if err != nil || r.Version != Highest || !strings.Contains(r.URL, "/"+Highest+"/") {
			t.Fatalf("latest %s: Latest() = %+v, %v; want %s", v, r, err, Highest)
		}
		if asked[v].Load() != 0 {
			t.Errorf("latest %s: its manifest was asked %d times", v, asked[v].Load())
		}
	}
	// one at or under it is taken as it is
	for _, v := range []string{"2.1.300", Highest} {
		if OverHighest(v) {
			t.Errorf("OverHighest(%s)", v)
		}
	}
	if !OverHighest("2.1.339") {
		t.Error("2.1.339 isn't over Highest")
	}
}

// A download over Highest steps back to Highest once: the next look
// removes the one over it, and downloads nothing again.
func TestKeepCurrentStepsBackFromOverHighest(t *testing.T) {
	highestRelease(t, "2.1.340")
	over := downloaded(t, "2.1.339")

	said, err := keepOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(said, "stepped back from 2.1.339 to "+Highest) {
		t.Errorf("said %q", said)
	}
	if p, v := Downloaded(); v != Highest || p == over {
		t.Fatalf("Downloaded() = %q, %q; want %s", p, v, Highest)
	}
	if said, err := keepOnce(context.Background()); err != nil || said != "" {
		t.Fatalf("second look: %q, %v", said, err)
	}
	if _, err := os.Stat(filepath.Dir(over)); !os.IsNotExist(err) {
		t.Errorf("2.1.339 is still there on the next look: %v", err)
	}
	if _, v := Downloaded(); v != Highest {
		t.Errorf("Downloaded() is %s after the second look", v)
	}
}

// Downloaded runs one over Highest only when it is the only one.
func TestDownloadedTakesHighestOverANewerOne(t *testing.T) {
	keepRelease(t, Highest)
	downloaded(t, "2.1.339")
	if _, v := Downloaded(); v != "2.1.339" {
		t.Fatalf("alone: Downloaded() is %s", v)
	}
	downloaded(t, "2.1.300")
	if _, v := Downloaded(); v != "2.1.300" {
		t.Fatalf("Downloaded() is %s; want 2.1.300 over 2.1.339", v)
	}
	if !Better("2.1.300", "2.1.339") || Better("2.1.339", "2.1.300") || !Better("2.1.340", "2.1.339") || !Better(Highest, "2.1.300") {
		t.Fatal("Better orders them wrong")
	}
}
