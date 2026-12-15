package gui

// Settings › Growth policy's compression of a foreign conversation (T-358):
// turned on, the model it goes through is checked as the API key provider
// magpie will ask, the saved one again when it is turned on; turned off,
// the model it had is kept, so turning it on again asks the same one.

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

func TestCompressForeignRoute(t *testing.T) {
	sandboxHome(t)
	if err := provider.Save(provider.Provider{ID: "probe", Name: "Probe", Chat: "https://example.invalid/v1", Key: "k", Models: []string{"cheap"}}); err != nil {
		t.Fatal(err)
	}
	h := Handler(nil, nil)
	post := func(body string) (int, settings.Settings) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/settings/compress-foreign", strings.NewReader(body)))
		if rec.Code != 200 {
			return rec.Code, settings.Settings{}
		}
		var v struct {
			CompressForeign bool   `json:"compressForeign"`
			CompressModel   string `json:"compressModel"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		s := settings.Load()
		if s.CompressForeign != v.CompressForeign || s.CompressModel != v.CompressModel {
			t.Fatalf("the answer %+v isn't what was saved %v/%q", v, s.CompressForeign, s.CompressModel)
		}
		return rec.Code, s
	}
	if code, s := post(`{"on":true,"model":"probe/cheap"}`); code != 200 || !s.CompressForeign || s.CompressModel != "probe/cheap" {
		t.Fatalf("%d %v %q", code, s.CompressForeign, s.CompressModel)
	}
	// a model the provider doesn't list is refused
	if code, _ := post(`{"on":true,"model":"probe/missing"}`); code == 200 {
		t.Fatal("a model the provider doesn't list was saved")
	}
	// off keeps the model it had
	if code, s := post(`{"on":false,"model":""}`); code != 200 || s.CompressForeign || s.CompressModel != "probe/cheap" {
		t.Fatalf("%d %v %q", code, s.CompressForeign, s.CompressModel)
	}
	// on again, the saved model is checked again: one no provider serves
	// now is refused here, not by every long turn afterwards
	s := settings.Load()
	s.CompressModel = "gone/cheap"
	if err := settings.Save(s); err != nil {
		t.Fatal(err)
	}
	if code, _ := post(`{"on":true,"model":"gone/cheap"}`); code == 200 {
		t.Fatal("turning on a model no provider serves was saved")
	}
}

// The threshold a foreign conversation is compressed from is set in the
// same row (T-359): any whole number of tokens above 0, kept until it is
// changed, cleared back to 100K by null, and refused with a readable error
// for 0, a negative number, a fraction or a word — never saved as it came.
func TestCompressForeignThresholdRoute(t *testing.T) {
	sandboxHome(t)
	if err := provider.Save(provider.Provider{ID: "probe", Name: "Probe", Chat: "https://example.invalid/v1", Key: "k", Models: []string{"cheap"}}); err != nil {
		t.Fatal(err)
	}
	h := Handler(nil, nil)
	at := func(t *testing.T, from *int) {
		t.Helper()
		s, err := settings.LoadChecked()
		if err != nil {
			t.Fatal(err)
		}
		s.CompressForeign, s.CompressModel, s.CompressFrom = true, "probe/cheap", from
		if err := settings.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	post := func(body string) (int, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/settings/compress-foreign", strings.NewReader(body)))
		return rec.Code, rec.Body.String()
	}
	got := func(t *testing.T) *int {
		t.Helper()
		return settings.Load().CompressFrom
	}
	// any whole number above 0 is taken as it is, with the switch and model
	// the row sends with it
	if code, body := post(`{"on":true,"model":"probe/cheap","from":60000}`); code != 200 {
		t.Fatalf("60000: %d %s", code, body)
	}
	if f := got(t); f == nil || *f != 60_000 {
		t.Fatalf("60000 saved as %v", f)
	}
	// left out, the threshold stands as it was
	if code, body := post(`{"on":true,"model":"probe/cheap"}`); code != 200 {
		t.Fatalf("without from: %d %s", code, body)
	}
	if f := got(t); f == nil || *f != 60_000 {
		t.Fatalf("the threshold without from is %v, want 60000", f)
	}
	// 0, a negative number, a fraction and a word are all refused, each
	// with a message that says what it takes
	for _, body := range []string{
		`{"on":true,"model":"probe/cheap","from":0}`,
		`{"on":true,"model":"probe/cheap","from":-5}`,
		`{"on":true,"model":"probe/cheap","from":60000.5}`,
		`{"on":true,"model":"probe/cheap","from":"60000"}`,
		`{"on":true,"model":"probe/cheap","from":true}`,
	} {
		code, said := post(body)
		if code != 400 {
			t.Fatalf("%s: %d %s", body, code, said)
		}
		if !strings.Contains(said, "tokens") || !strings.Contains(said, "error") {
			t.Fatalf("%s: %s", body, said)
		}
		if f := got(t); f == nil || *f != 60_000 {
			t.Fatalf("%s changed the threshold to %v", body, f)
		}
	}
	// null clears it back to 100K
	if code, body := post(`{"on":true,"model":"probe/cheap","from":null}`); code != 200 {
		t.Fatalf("null: %d %s", code, body)
	}
	if f := got(t); f != nil {
		t.Fatalf("null left %v, want the default", f)
	}
	// the threshold alone leaves the switch and the model as they are: a
	// field the body leaves out is kept, never read as off or as no model
	if code, body := post(`{"from":50000}`); code != 200 {
		t.Fatalf("from alone: %d %s", code, body)
	}
	s := settings.Load()
	if !s.CompressForeign || s.CompressModel != "probe/cheap" || s.CompressFrom == nil || *s.CompressFrom != 50_000 {
		t.Fatalf("from alone: on %v, model %q, from %v", s.CompressForeign, s.CompressModel, s.CompressFrom)
	}
	// a body past what the row sends is refused unread, and a refused value
	// is said back cut short, never the caller's whole body
	if code, _ := post(`{"on":true,"model":"probe/cheap","from":"` + strings.Repeat("a", 20_000) + `"}`); code == 200 {
		t.Fatal("a 20K body was saved")
	}
	if code, said := post(`{"on":true,"model":"probe/cheap","from":"` + strings.Repeat("a", 4_000) + `"}`); code != 400 || len(said) > 300 {
		t.Fatalf("a long value: %d, %d bytes said", code, len(said))
	}
	// a value kept while the switch is off, and read back on turning it on
	at(t, nil)
	if code, body := post(`{"on":false,"model":"","from":50000}`); code != 200 {
		t.Fatalf("off with 50000: %d %s", code, body)
	}
	if f := got(t); f == nil || *f != 50_000 {
		t.Fatalf("50000 with the switch off saved as %v", f)
	}
	s = settings.Load()
	if s.CompressForeign || s.CompressModel != "probe/cheap" {
		t.Fatalf("off with 50000: on %v, model %q", s.CompressForeign, s.CompressModel)
	}
}
