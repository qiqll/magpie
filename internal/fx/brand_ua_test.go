package fx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yetone/magpie/internal/brand"
)

// The rate fetch names itself by the brand (T-315): brand≠magpie never
// sends magpie's name.
func TestBrandRateAsksAsUserAgent(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	Reset()
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		w.Write([]byte(`{"result":"success","rates":{"CNY":7.2}}`))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(brand.SetForTest("tools"))
	restore := SetRateURL(srv.URL)
	t.Cleanup(restore)
	if _, err := fetchLive(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ua != "tools" {
		t.Fatalf("User-Agent %q, want tools", ua)
	}
}
