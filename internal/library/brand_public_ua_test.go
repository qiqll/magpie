package library

import (
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/brand"
)

// The library's public fetches (GitHub API, skills repositories, rtk
// releases) name themselves by the brand (T-315).
func TestBrandPublicFetchesAskAsUserAgent(t *testing.T) {
	var got []string
	body := []byte("hello")
	h := sha1.New()
	h.Write([]byte("blob " + strconv.Itoa(len(body)) + "\x00"))
	h.Write(body)
	sum := h.Sum(nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("User-Agent"))
		switch {
		case strings.HasSuffix(r.URL.Path, "/releases/latest"):
			w.Header().Set("Location", "/releases/tag/v0.1.0")
			w.WriteHeader(http.StatusFound)
		default:
			w.Write(body)
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(brand.SetForTest("tools"))

	if _, _, _, err := apiGet(srv.URL+"/api", 1<<10); err != nil {
		t.Fatal(err)
	}
	oldRaw := rawURL
	rawURL = func(repo, ref, path string) string { return srv.URL + "/raw/" + path }
	t.Cleanup(func() { rawURL = oldRaw })
	if err := fetchBlob(srv.Client(), Source{Repo: "o/r", Ref: "main"}, "a", hex.EncodeToString(sum[:]), t.TempDir()+"/a", false); err != nil {
		t.Fatal(err)
	}
	oldTar := tarballURL
	tarballURL = func(repo, ref string) string { return srv.URL + "/tar/" + repo }
	t.Cleanup(func() { tarballURL = oldTar })
	_, _ = fetchWhole(Source{Repo: "o/r", Ref: "main"}, "")
	oldRel, oldAPI := rtkReleases, rtkReleasesAPI
	rtkReleases, rtkReleasesAPI = srv.URL+"/releases/latest", srv.URL+"/api"
	t.Cleanup(func() { rtkReleases, rtkReleasesAPI = oldRel, oldAPI })
	rtkLatest.Lock()
	rtkLatest.v, rtkLatest.next = "", rtkLatest.next
	rtkLatest.Unlock()
	_, _ = latestRTK()
	if _, err := rtkFetch(srv.URL + "/rtk.tar.gz"); err != nil {
		t.Fatal(err)
	}
	if len(got) < 5 {
		t.Fatalf("asked %d times, want at least 5: %v", len(got), got)
	}
	for _, ua := range got {
		if ua != "tools" {
			t.Fatalf("User-Agent %q, want tools (all %q)", ua, got)
		}
	}
}
