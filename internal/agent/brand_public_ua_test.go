package agent

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/brand"
)

// The agent CLI update checks ask npm and a vendor's release channel under
// the brand's name (T-315).
func TestBrandCLIUpdatesAskAsUserAgent(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("User-Agent"))
		if strings.HasSuffix(r.URL.Path, "/latest") {
			w.Write([]byte(`{"version":"1.2.3"}`))
			return
		}
		w.Write([]byte("1.2.3\n"))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(brand.SetForTest("tools"))
	oldReg := npmRegistry
	npmRegistry = srv.URL + "/"
	t.Cleanup(func() { npmRegistry = oldReg })
	oldRel := grokReleases
	grokReleases = []string{srv.URL + "/"}
	t.Cleanup(func() { grokReleases = oldRel })
	if _, err := npmLatest("x"); err != nil {
		t.Fatal(err)
	}
	if _, err := channelVersion(srv.URL + "/stable"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "tools" || got[1] != "tools" {
		t.Fatalf("User-Agent %q, want tools for both", got)
	}
}
