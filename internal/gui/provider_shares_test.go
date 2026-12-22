package gui

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// Settings › Growth policy sets how many users an account of a provider
// may be bound to by tier (T-243): POST /api/settings/provider-shares
// keeps each tier by its name in user-tiers.json (an alias, another
// case), takes 0 to 1000, and refuses a tier the file hasn't, a share out
// of range or a provider not in Providers, writing nothing; none clears
// the provider, and the page is told the tiers, their shares and the
// providers.
func TestTierSharesByProviderSaved(t *testing.T) {
	sandboxHome(t)
	if _, err := provider.Add(provider.Provider{ID: "own", Name: "Own", Chat: "http://127.0.0.1:1/v1", Key: "sk-own", Models: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	srv := Handler(nil, nil)
	post := func(body string) (int, settingsJSON) {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/settings/provider-shares", strings.NewReader(body)))
		var s settingsJSON
		if rec.Code == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
				t.Fatal(err)
			}
		}
		return rec.Code, s
	}
	code, s := post(`{"provider":"own","shares":{"FREE":10,"2":2,"pro":0}}`)
	if want := map[string]int{"free": 10, "plus": 2, "pro": 0}; code != 200 || !maps.Equal(settings.Load().ProviderShares["own"], want) || !maps.Equal(s.ProviderShares["own"], want) {
		t.Fatalf("%d %v", code, settings.Load().ProviderShares)
	}
	if len(s.ShareTiers) != 4 || s.ShareTiers[0].Name != "free" || s.ShareTiers[0].Share != 2 || s.ShareTiers[1].Aliases[0] != "2" || s.ShareMost != 1000 {
		t.Fatalf("tiers: %+v %d", s.ShareTiers, s.ShareMost)
	}
	if !strings.Contains(func() string { b, _ := json.Marshal(s.ShareProviders); return string(b) }(), `{"id":"own","name":"Own"}`) {
		t.Fatalf("providers: %+v", s.ShareProviders)
	}
	for _, body := range []string{
		`{"provider":"own","shares":{"gold":2}}`,
		`{"provider":"own","shares":{"free":-1}}`,
		`{"provider":"own","shares":{"free":1001}}`,
		`{"provider":"own","shares":{"free":2,"1":3}}`,
		`{"provider":"gone","shares":{"free":2}}`,
		`{"provider":"","shares":{"free":2}}`,
	} {
		if code, _ := post(body); code != 400 || settings.Load().ProviderShares["own"]["free"] != 10 || len(settings.Load().ProviderShares) != 1 {
			t.Fatalf("%s: %d %v", body, code, settings.Load().ProviderShares)
		}
	}
	if code, _ := post(`{"provider":"own","shares":null}`); code != 200 || settings.Load().ProviderShares != nil {
		t.Fatalf("cleared: %d %v", code, settings.Load().ProviderShares)
	}
	// a provider gone from Providers can still be cleared
	if code, _ := post(`{"provider":"gone","shares":{}}`); code != 200 {
		t.Fatalf("gone cleared: %d", code)
	}
}

// Settings › Growth policy sets the low use under which an account of a
// provider takes one free user more (T-279): POST
// /api/settings/provider-low-use keeps 1 to 100 for a provider in
// Providers, refuses anything else writing nothing, and null clears it,
// a provider gone from Providers too.
func TestTierLowUseByProviderSaved(t *testing.T) {
	sandboxHome(t)
	if _, err := provider.Add(provider.Provider{ID: "own", Name: "Own", Chat: "http://127.0.0.1:1/v1", Key: "sk-own", Models: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	srv := Handler(nil, nil)
	post := func(body string) (int, settingsJSON) {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/settings/provider-low-use", strings.NewReader(body)))
		var s settingsJSON
		if rec.Code == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
				t.Fatal(err)
			}
		}
		return rec.Code, s
	}
	code, s := post(`{"provider":"own","percent":10}`)
	if want := map[string]int{"own": 10}; code != 200 || !maps.Equal(settings.Load().ProviderLowUse, want) || !maps.Equal(s.ProviderLowUse, want) || s.LowUseMost != 100 {
		t.Fatalf("%d %v %d", code, settings.Load().ProviderLowUse, s.LowUseMost)
	}
	for _, body := range []string{
		`{"provider":"own","percent":0}`,
		`{"provider":"own","percent":101}`,
		`{"provider":"own","percent":-3}`,
		`{"provider":"own","percent":"10"}`,
		`{"provider":"gone","percent":10}`,
		`{"provider":"","percent":10}`,
	} {
		if code, _ := post(body); code != 400 || !maps.Equal(settings.Load().ProviderLowUse, map[string]int{"own": 10}) {
			t.Fatalf("%s: %d %v", body, code, settings.Load().ProviderLowUse)
		}
	}
	if code, _ := post(`{"provider":"own","percent":null}`); code != 200 || settings.Load().ProviderLowUse != nil {
		t.Fatalf("cleared: %d %v", code, settings.Load().ProviderLowUse)
	}
	if code, _ := post(`{"provider":"gone"}`); code != 200 {
		t.Fatalf("gone cleared: %d", code)
	}
}

// Settings › Growth policy sets how many users an account of a provider's
// plan type is bound to, by tier (T-362): POST
// /api/settings/provider-shares with a plan keeps it by the plan's
// lower-cased name, apart from the provider's shares by tier; none clears
// that plan's policy, and a plan type or a share it can't take is refused,
// writing nothing.
func TestPlanSharesByProviderSaved(t *testing.T) {
	sandboxHome(t)
	if _, err := provider.Add(provider.Provider{ID: "own", Name: "Own", Chat: "http://127.0.0.1:1/v1", Key: "sk-own", Models: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	srv := Handler(nil, nil)
	post := func(body string) (int, settingsJSON) {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/settings/provider-shares", strings.NewReader(body)))
		var s settingsJSON
		if rec.Code == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
				t.Fatal(err)
			}
		}
		return rec.Code, s
	}
	// the provider's shares by tier stay apart from its plans'
	code, s := post(`{"provider":"own","shares":{"free":4}}`)
	if code != 200 || !maps.Equal(settings.Load().ProviderShares["own"], map[string]int{"free": 4}) {
		t.Fatalf("by tier: %d %v", code, settings.Load().ProviderShares)
	}
	code, s = post(`{"provider":"own","plan":"Pro","shares":{"free":1,"2":2}}`)
	if want := map[string]map[string]int{"pro": {"free": 1, "plus": 2}}; code != 200 || !reflect.DeepEqual(settings.Load().ProviderPlanShares["own"], want) || !reflect.DeepEqual(s.ProviderPlanShares, settings.Load().ProviderPlanShares) || s.PlanMost != 64 {
		t.Fatalf("by plan: %d %v", code, settings.Load().ProviderPlanShares)
	}
	if !maps.Equal(settings.Load().ProviderShares["own"], map[string]int{"free": 4}) {
		t.Fatalf("a plan's shares were written over: %v", settings.Load().ProviderShares)
	}
	// the state names each provider's plans, the user's first
	if got := s.SharePlans["own"]; len(got) != 0 {
		t.Fatalf("sharePlans %v", s.SharePlans)
	}
	for _, body := range []string{
		`{"provider":"own","plan":"  ","shares":{"free":1}}`,
		`{"provider":"own","plan":"pro","shares":{"gold":1}}`,
		`{"provider":"own","plan":"pro","shares":{"free":-1}}`,
		`{"provider":"own","plan":"pro","shares":{"free":1001}}`,
		`{"provider":"gone","plan":"pro","shares":{"free":1}}`,
		`{"provider":"","plan":"pro","shares":{"free":1}}`,
	} {
		if code, _ := post(body); code != 400 || !reflect.DeepEqual(settings.Load().ProviderPlanShares["own"], map[string]map[string]int{"pro": {"free": 1, "plus": 2}}) {
			t.Fatalf("%s: %d %v", body, code, settings.Load().ProviderPlanShares)
		}
	}
	// none clears that plan's policy, the provider's shares by tier kept
	if code, _ := post(`{"provider":"own","plan":"pro","shares":null}`); code != 200 || settings.Load().ProviderPlanShares != nil || !maps.Equal(settings.Load().ProviderShares["own"], map[string]int{"free": 4}) {
		t.Fatalf("cleared: %d %v %v", code, settings.Load().ProviderPlanShares, settings.Load().ProviderShares)
	}
	// a hand-written spelling of a plan is cleared by its PlanKey too, and
	// folded into one key when set (T-362 review)
	st := settings.Load()
	st.ProviderPlanShares = map[string]map[string]map[string]int{"own": {"Pro": {"free": 1}}}
	if err := settings.Save(st); err != nil {
		t.Fatal(err)
	}
	if code, _ := post(`{"provider":"own","plan":"pro","shares":null}`); code != 200 || settings.Load().ProviderPlanShares != nil {
		t.Fatalf("a hand-written spelling not cleared: %d %v", code, settings.Load().ProviderPlanShares)
	}
	st = settings.Load()
	st.ProviderPlanShares = map[string]map[string]map[string]int{"own": {"Pro": {"free": 1}}}
	if err := settings.Save(st); err != nil {
		t.Fatal(err)
	}
	if code, _ := post(`{"provider":"own","plan":"pro","shares":{"free":2}}`); code != 200 || !reflect.DeepEqual(settings.Load().ProviderPlanShares["own"], map[string]map[string]int{"pro": {"free": 2}}) {
		t.Fatalf("a hand-written spelling not folded: %d %v", code, settings.Load().ProviderPlanShares)
	}
	// a provider's shares by tier removed take its plans with them
	if code, _ := post(`{"provider":"own","plan":"free","shares":{"free":2}}`); code != 200 || settings.Load().ProviderPlanShares == nil {
		t.Fatalf("a plan: %d %v", code, settings.Load().ProviderPlanShares)
	}
	if code, _ := post(`{"provider":"own","shares":null}`); code != 200 || settings.Load().ProviderShares != nil || settings.Load().ProviderPlanShares != nil {
		t.Fatalf("removed: %d %v %v", code, settings.Load().ProviderShares, settings.Load().ProviderPlanShares)
	}
}

// Users of different tiers may share one account only of the providers
// the user turns it on for (T-362): POST
// /api/settings/provider-shares-mix-tiers keeps one provider's, and off is
// what every gateway did before.
func TestPlanSharesMixTiersSaved(t *testing.T) {
	sandboxHome(t)
	var ids []string
	for _, id := range []string{"mixone", "mixtwo"} {
		got, err := provider.Add(provider.Provider{ID: id, Name: id, Chat: "http://127.0.0.1:1/v1", Key: "sk-" + id, Models: []string{"m1"}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, got)
	}
	a, b := ids[0], ids[1]
	srv := Handler(nil, nil)
	post := func(body string) (int, settingsJSON) {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/settings/provider-shares-mix-tiers", strings.NewReader(body)))
		var s settingsJSON
		if rec.Code == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
				t.Fatal(err)
			}
		}
		if rec.Code != 200 {
			t.Logf("post %s: %d %s", body, rec.Code, rec.Body.String())
		}
		return rec.Code, s
	}
	mix := func() settings.MixTiers { return settings.Load().ProviderSharesMixTiers }
	if mix().Any() {
		t.Fatal("mixing on before any is set")
	}
	if code, s := post(fmt.Sprintf(`{"provider":%q,"on":true}`, a)); code != 200 || !mix().For(a) || mix().For(b) || !s.ProviderSharesMixTiers[a] || s.ProviderSharesMixTiers[b] {
		t.Fatalf("a on: %d %v", code, mix())
	}
	if code, _ := post(fmt.Sprintf(`{"provider":%q,"on":true}`, b)); code != 200 || !mix().For(b) {
		t.Fatalf("b on: %d %v", code, mix())
	}
	if code, _ := post(fmt.Sprintf(`{"provider":%q,"on":false}`, a)); code != 200 || mix().For(a) || !mix().For(b) {
		t.Fatalf("a off: %d %v", code, mix())
	}
	if code, _ := post(fmt.Sprintf(`{"provider":%q,"on":false}`, b)); code != 200 || mix() != nil {
		t.Fatalf("all off: %d %v", code, mix())
	}
	if code, _ := post(`{"on":true}`); code != 400 {
		t.Fatalf("no provider: %d", code)
	}
	if code, _ := post(`{"provider":"nope","on":true}`); code != 400 {
		t.Fatalf("a provider not in Providers: %d", code)
	}
	if code, _ := post(fmt.Sprintf(`{"provider":%q,"on":"yes"}`, a)); code != 400 {
		t.Fatalf("words: %d", code)
	}
}

// Settings › Growth policy names each provider's plan types (T-362), the
// account editor's too: POST /api/settings/provider-plans keeps them
// cleaned, once whatever the case, none for the vendor's, and a plan type
// it can't take is refused.
func TestProviderPlansSaved(t *testing.T) {
	sandboxHome(t)
	if _, err := provider.Add(provider.Provider{ID: "own", Name: "Own", Chat: "http://127.0.0.1:1/v1", Key: "sk-own", Models: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	srv := Handler(nil, nil)
	post := func(body string) (int, settingsJSON) {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/settings/provider-plans", strings.NewReader(body)))
		var s settingsJSON
		if rec.Code == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
				t.Fatal(err)
			}
		}
		return rec.Code, s
	}
	code, s := post(`{"provider":"own","plans":[" Pro ","pro","Team",""]}`)
	if want := []string{"Pro", "Team"}; code != 200 || !slices.Equal(settings.Load().ProviderPlans["own"], want) || !slices.Equal(s.SharePlans["own"], want) || s.PlanMost != 64 {
		t.Fatalf("%d %v %v", code, settings.Load().ProviderPlans, s.SharePlans)
	}
	for _, body := range []string{
		`{"provider":"gone","plans":["pro"]}`,
		`{"provider":"","plans":["pro"]}`,
		`{"provider":"own","plans":["` + strings.Repeat("p", 65) + `"]}`,
	} {
		if code, _ := post(body); code != 400 || !slices.Equal(settings.Load().ProviderPlans["own"], []string{"Pro", "Team"}) {
			t.Fatalf("%s: %d %v", body, code, settings.Load().ProviderPlans)
		}
	}
	if code, _ := post(`{"provider":"own","plans":null}`); code != 200 || settings.Load().ProviderPlans != nil {
		t.Fatalf("cleared: %d %v", code, settings.Load().ProviderPlans)
	}
	if code, _ := post(`{"provider":"gone","plans":null}`); code != 200 {
		t.Fatalf("gone cleared: %d", code)
	}
}

// A provider has shares for at most settings.ProviderPlansMost plans
// (T-362): the list can't grow without bound, and one already set is
// changed all the same.
func TestPlanSharesByProviderAreBounded(t *testing.T) {
	sandboxHome(t)
	if _, err := provider.Add(provider.Provider{ID: "own", Name: "Own", Chat: "http://127.0.0.1:1/v1", Key: "sk-own", Models: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	srv := Handler(nil, nil)
	post := func(body string) int {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/settings/provider-shares", strings.NewReader(body)))
		return rec.Code
	}
	for i := range settings.ProviderPlansMost {
		if code := post(`{"provider":"own","plan":"p` + strconv.Itoa(i) + `","shares":{"free":1}}`); code != 200 {
			t.Fatalf("plan %d: %d", i, code)
		}
	}
	if code := post(`{"provider":"own","plan":"one-too-many","shares":{"free":1}}`); code != 400 {
		t.Fatalf("one plan too many: %d", code)
	}
	if code := post(`{"provider":"own","plan":"p0","shares":{"free":2}}`); code != 200 {
		t.Fatalf("a plan already set: %d", code)
	}
	if len(settings.Load().ProviderPlanShares["own"]) != settings.ProviderPlansMost {
		t.Fatalf("plans kept %d", len(settings.Load().ProviderPlanShares["own"]))
	}
}
