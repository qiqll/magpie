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
