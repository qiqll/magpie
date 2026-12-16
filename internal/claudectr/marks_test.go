//go:build unix

package claudectr

// T-386: what magpie writes in a container account's config folder is
// written in the container, by the wrapper, never through a link there.

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The wrapper's --mark marks onboarding done and the folders trusted in
// the config folder's .claude.json, every other key and number kept.
func TestWrapperMarksTheConfig(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, ".claude.json")
	if err := os.WriteFile(profile, []byte(`{"numStartups": 3, "big": 12345678901234567890, "projects": {"/w": {"lastCost": 0.5}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := wrapper([]string{"--mark", dir, "--", "/w", "/home/dev/x"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	b, _ := os.ReadFile(profile)
	var m map[string]any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&m); err != nil {
		t.Fatal(err)
	}
	if m["hasCompletedOnboarding"] != true || m["numStartups"] != json.Number("3") || m["big"] != json.Number("12345678901234567890") {
		t.Fatalf("marked wrong: %s", b)
	}
	ps := m["projects"].(map[string]any)
	for _, k := range []string{"/w", "/home/dev/x"} {
		if p, _ := ps[k].(map[string]any); p == nil || p["hasTrustDialogAccepted"] != true {
			t.Fatalf("%s not trusted: %s", k, b)
		}
	}
	if ps["/w"].(map[string]any)["lastCost"] != json.Number("0.5") {
		t.Fatalf("a project's keys lost: %s", b)
	}
	if fi, _ := os.Stat(profile); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}

	// none there: made, onboarding alone
	empty := t.TempDir()
	if code := wrapper([]string{"--mark", empty, "--"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if b, _ := os.ReadFile(filepath.Join(empty, ".claude.json")); !strings.Contains(string(b), `"hasCompletedOnboarding": true`) {
		t.Fatalf("made: %s", b)
	}
}

// A .claude.json that is a link, or that doesn't parse, is left as it is,
// and the file a link names is never written.
func TestWrapperMarkLeavesALink(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(t.TempDir(), "other.json")
	was := []byte(`{"secret": 1}`)
	if err := os.WriteFile(other, was, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(dir, ".claude.json")); err != nil {
		t.Fatal(err)
	}
	if code := wrapper([]string{"--mark", dir, "--", "/w"}); code == 0 {
		t.Fatal("marked through a link")
	}
	if b, _ := os.ReadFile(other); !bytes.Equal(b, was) {
		t.Fatalf("the linked file was written: %s", b)
	}
	half := t.TempDir()
	if err := os.WriteFile(filepath.Join(half, ".claude.json"), []byte(`{"numSt`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := wrapper([]string{"--mark", half, "--"}); code == 0 {
		t.Fatal("a half-written file was marked")
	}
	if b, _ := os.ReadFile(filepath.Join(half, ".claude.json")); string(b) != `{"numSt` {
		t.Fatalf("a half-written file changed: %s", b)
	}
}

// The wrapper's --drop-session removes the session's file and folder from
// each project folder, and nothing for a bad id.
func TestWrapperDropsASession(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "projects", "-w")
	if err := os.MkdirAll(filepath.Join(proj, "s1", "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"s1.jsonl", "s2.jsonl"} {
		if err := os.WriteFile(filepath.Join(proj, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if code := wrapper([]string{"--drop-session", "s1", "--", proj}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, gone := range []string{"s1.jsonl", "s1"} {
		if _, err := os.Lstat(filepath.Join(proj, gone)); !os.IsNotExist(err) {
			t.Errorf("%s left", gone)
		}
	}
	if _, err := os.Stat(filepath.Join(proj, "s2.jsonl")); err != nil {
		t.Error("another session removed")
	}
	if code := wrapper([]string{"--drop-session", "../s2", "--", proj}); code == 0 {
		t.Error("a bad id taken")
	}
}

// MarkConfig and DropSession are a docker exec of the wrapper in the
// account's container, as its user, with the container's paths: a folder
// outside the account's config folder is never named.
func TestTargetMarksInTheContainer(t *testing.T) {
	dir := fakeDocker(t)
	tg := target(t, Config{})
	tg.Helper = "/usr/bin/true"
	if err := tg.MarkConfig(context.Background(), "/home/dev/work"); err != nil {
		t.Fatal(err)
	}
	inside := tg.Spec.ctrConfig()
	err := tg.DropSession(context.Background(), "s1",
		filepath.Join(tg.ConfigDir, "projects", "-w"), filepath.Join(filepath.Dir(tg.ConfigDir), "other", "projects", "-w"))
	if err != nil {
		t.Fatal(err)
	}
	log := read(t, filepath.Join(dir, "log"))
	for _, want := range []string{
		"ARGV exec --user 1000:1000 " + tg.Name + " /usr/bin/true " + RunCommand + " --mark " + inside + " -- /home/dev/work\n",
		"ARGV exec --user 1000:1000 " + tg.Name + " /usr/bin/true " + RunCommand + " --drop-session s1 -- " + inside + "/projects/-w\n",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("want %q in:\n%s", want, log)
		}
	}
	if strings.Contains(log, "other") {
		t.Fatalf("a folder outside the account's named:\n%s", log)
	}
	if err := tg.DropSession(context.Background(), "../x", filepath.Join(tg.ConfigDir, "projects", "-w")); err == nil {
		t.Fatal("a bad id taken")
	}
}
