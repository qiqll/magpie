package gui

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/renewal"
)

// An IP's recorded renewal (T-363) is read and kept through /api/ips with
// the rest of its record: a state magpie knows and a time, a time out of
// its bounds refused before anything is written.
func TestIPsRenewalRoute(t *testing.T) {
	sandboxHome(t)
	h := Handler(nil, nil)
	type answer struct {
		IPs []struct {
			IP    string          `json:"ip"`
			Renew renewal.Renewal `json:"renew"`
		} `json:"ips"`
		Rev string
	}
	serve := func(method, body string) (int, answer) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, "/api/ips", strings.NewReader(body)))
		var a answer
		if rec.Code == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
				t.Fatalf("%s", rec.Body)
			}
		}
		return rec.Code, a
	}
	at := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Second)
	code, a := serve("POST", `{"rev":"","ips":[{"ip":"203.0.113.9","renew":{"state":"renewed","at":"`+at.Format(time.RFC3339)+`"}}]}`)
	if code != 200 || len(a.IPs) != 1 || a.IPs[0].Renew.State != renewal.Renewed || !a.IPs[0].Renew.At.Equal(at) {
		t.Fatalf("kept: %d %+v", code, a)
	}
	// read back the same
	if code, a := serve("GET", ""); code != 200 || len(a.IPs) != 1 || a.IPs[0].Renew.State != renewal.Renewed {
		t.Fatalf("read back: %d %+v", code, a)
	}
	// refused: an unknown state, a time before 2000, a future one past bounds
	for _, renew := range []string{
		`{"state":"paid"}`,
		`{"state":"renewed","at":"1999-12-31T00:00:00Z"}`,
		`{"state":"renewed","at":"` + time.Now().AddDate(11, 0, 0).Format(time.RFC3339) + `"}`,
	} {
		if code, _ := serve("POST", `{"rev":"`+a.Rev+`","ips":[{"ip":"203.0.113.9","renew":`+renew+`}]}`); code == 200 {
			t.Errorf("%s was kept", renew)
		}
	}
	if _, a := serve("GET", ""); a.IPs[0].Renew.State != renewal.Renewed {
		t.Fatalf("a refusal wrote over the list: %+v", a)
	}
}
