package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yetone/magpie/internal/brand"
)

// The partners feed is asked under the brand's name (T-315).
func TestBrandPartnersAskAsUserAgent(t *testing.T) {
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		w.Write([]byte(`{"partners":[]}`))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(brand.SetForTest("tools"))
	if _, err := fetchPartners(context.Background(), srv.URL); err != nil {
		t.Fatal(err)
	}
	if ua != "tools" {
		t.Fatalf("User-Agent %q, want tools", ua)
	}
}
