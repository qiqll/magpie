package davsync

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/brand"
)

// uaSeen keeps the User-Agent a request went with, and answers 200.
type uaSeen struct{ ua string }

func (s *uaSeen) RoundTrip(r *http.Request) (*http.Response, error) {
	s.ua = r.Header.Get("User-Agent")
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}")), Header: http.Header{}, Request: r}, nil
}

// Sync's GitHub requests go under the brand's name, not magpie's
// (T-302); unset, as magpie-sync as before.
func TestBrandGitHubSyncAsksAsIt(t *testing.T) {
	seen := &uaSeen{}
	g := &github{repo: "o/r", token: "t", client: &http.Client{Transport: seen}}
	t.Cleanup(brand.SetForTest(""))
	if res, err := g.send(context.Background(), "GET", "contents", nil, "application/json", ""); err == nil {
		res.Body.Close()
	}
	if seen.ua != "magpie-sync" {
		t.Fatalf("unset: asked as %q", seen.ua)
	}
	brand.SetForTest("tools")
	if res, err := g.send(context.Background(), "GET", "contents", nil, "application/json", ""); err == nil {
		res.Body.Close()
	}
	if seen.ua != "tools-sync" {
		t.Fatalf("brand tools: asked as %q", seen.ua)
	}
}
