package gui

import (
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/renewal"
)

// An account's renewal (T-363) is set, changed and cleared through
// provider/accountrenewal, and the providers list says it by the account
// in lower case; a state magpie doesn't know and a time out of its bounds
// are refused with 400.
func TestAccountRenewalRoute(t *testing.T) {
	home := sandboxHome(t)
	jwt := func(claims any) string {
		b, _ := json.Marshal(claims)
		return "e30." + base64.RawURLEncoding.EncodeToString(b) + ".sig"
	}
	auth := map[string]any{"auth_mode": "chatgpt", "tokens": map[string]any{
		"id_token":     jwt(map[string]any{"email": "paid@example.com", "https://api.openai.com/auth": map[string]any{"chatgpt_plan_type": "plus", "chatgpt_account_id": "paid"}}),
		"access_token": jwt(map[string]any{"exp": time.Now().Add(24 * time.Hour).Unix()}), "refresh_token": "fake-refresh", "account_id": "paid",
	}}
	b, _ := json.Marshal(auth)
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "auth.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	provider.ForgetAccounts()
	t.Cleanup(provider.ForgetAccounts)
	catalog.Reset()
	t.Cleanup(catalog.Reset)

	h := Handler(nil, nil)
	post := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/provider/accountrenewal", strings.NewReader(body)))
		return rec
	}
	said := func(rec *httptest.ResponseRecorder) renewal.Renewal {
		t.Helper()
		var out struct {
			Providers []providerJSON `json:"providers"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		for _, p := range out.Providers {
			if p.ID == "codex" {
				return p.AccountRenewals["paid@example.com"]
			}
		}
		t.Fatalf("no Codex listed: %s", rec.Body)
		return renewal.Renewal{}
	}
	at := time.Now().Add(-24 * time.Hour).UTC().Truncate(time.Second)
	rec := post(`{"id":"codex","account":"Paid@example.com","state":"renewed","at":"` + at.Format(time.RFC3339) + `"}`)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := said(rec); got.State != renewal.Renewed || !got.At.Equal(at) {
		t.Fatalf("the list says %+v", got)
	}
	// the state alone, then the time alone
	if rec := post(`{"id":"codex","account":"paid@example.com","state":"expired"}`); rec.Code != 200 || said(rec).State != renewal.Expired || !said(rec).At.IsZero() {
		t.Fatalf("state alone: %d %s", rec.Code, rec.Body)
	}
	if rec := post(`{"id":"codex","account":"paid@example.com","at":"` + at.Format(time.RFC3339) + `"}`); rec.Code != 200 || said(rec).State != "" || !said(rec).At.Equal(at) {
		t.Fatalf("time alone: %d %s", rec.Code, rec.Body)
	}
	// cleared, nothing is said and nothing is kept
	if rec := post(`{"id":"codex","account":"paid@example.com","state":"","at":""}`); rec.Code != 200 || !said(rec).IsZero() {
		t.Fatalf("cleared: %d %+v", rec.Code, said(rec))
	}
	if _, ok := provider.AccountRenewalOf("codex", "paid@example.com"); ok {
		t.Fatal("cleared, providers.json keeps it")
	}
	for _, body := range []string{
		`{"id":"codex","account":"paid@example.com","at":"2026-12-01"}`,
		`{"id":"codex","account":"paid@example.com","state":"paid"}`,
		`{"id":"codex","account":"paid@example.com","state":"renewed","at":"1999-01-01T00:00:00Z"}`,
		`{"id":"codex","account":"nobody@example.com","state":"renewed"}`,
	} {
		if rec := post(body); rec.Code == 200 {
			t.Errorf("%s: kept", body)
		}
	}
}
