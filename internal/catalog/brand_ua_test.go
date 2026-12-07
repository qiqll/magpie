package catalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// A vendor's model list, Gemini's and a public catalog are asked with
// UserAgent, which the brand package sets to the brand (T-302): never
// with magpie's name written in.
func TestBrandModelListsAskAsUserAgent(t *testing.T) {
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.URL.Path+" "+r.Header.Get("User-Agent"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[],"models":[]}`))
	}))
	t.Cleanup(srv.Close)
	was := UserAgent
	UserAgent = func() string { return "tools" }
	t.Cleanup(func() { UserAgent = was })
	wasPublic := PublicCatalogs["127.0.0.1"]
	PublicCatalogs["127.0.0.1"] = srv.URL + "/public"
	t.Cleanup(func() {
		if wasPublic == "" {
			delete(PublicCatalogs, "127.0.0.1")
		} else {
			PublicCatalogs["127.0.0.1"] = wasPublic
		}
	})
	ctx := context.Background()
	fetchPage(ctx, srv.URL+"/v1/models", "k", false, nil)
	geminiPage(ctx, srv.URL+"/v1beta/models", "k", nil)
	PublicDrawers(ctx, srv.URL)
	mu.Lock()
	defer mu.Unlock()
	want := []string{"/v1/models tools", "/v1beta/models tools", "/public tools"}
	if len(got) != len(want) {
		t.Fatalf("asked %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("asked %q, want %q", got[i], want[i])
		}
	}
}
