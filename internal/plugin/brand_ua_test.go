package plugin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yetone/magpie/internal/brand"
	"github.com/yetone/magpie/internal/source"
)

// The plugin market and registry fetches are asked under the brand's name
// (T-315).
func TestBrandPluginFetchesAskAsUserAgent(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("User-Agent"))
		w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(brand.SetForTest("tools"))
	ctx := context.Background()
	if _, err := fetchJSONFrom(ctx, srv.URL+"/market.json", 1<<10, source.DoOfficial); err != nil {
		t.Fatal(err)
	}
	if _, err := fetchRegistry(ctx, srv.URL+"/registry", "tok", 1<<10); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "tools" || got[1] != "tools" {
		t.Fatalf("User-Agent %q, want tools for both", got)
	}
}
