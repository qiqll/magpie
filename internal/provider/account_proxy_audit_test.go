package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/netproxy"
	"github.com/yetone/magpie/internal/settings"
)

// choiceRecorder wraps a RoundTripper and notes the proxy choice
// (netproxy.Choice) each request's context names.
type choiceRecorder struct {
	next http.RoundTripper
	mu   sync.Mutex
	got  []string
}

func (c *choiceRecorder) RoundTrip(r *http.Request) (*http.Response, error) {
	c.mu.Lock()
	c.got = append(c.got, netproxy.Choice(r.Context()))
	c.mu.Unlock()
	return c.next.RoundTrip(r)
}

func (c *choiceRecorder) choices() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.got...)
}

// An import's checks with the vendor go through the subscription's proxy,
// as the account's requests will: a ChatGPT sign-in's refresh and an
// account's Claude profile alike. Without one, the global one (here
// nothing reaches the vendor at all).
func TestImportCodexGoesThroughTheSubscriptionProxy(t *testing.T) {
	claudeHome(t)
	dialed := dialsOut(t)
	var mu sync.Mutex
	var saw []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		saw = append(saw, r.URL.String())
		mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		var rt string
		if strings.Contains(r.Header.Get("Content-Type"), "json") {
			var m map[string]string
			json.Unmarshal(b, &m)
			rt = m["refresh_token"]
		} else {
			v, _ := url.ParseQuery(string(b))
			rt = v.Get("refresh_token")
		}
		who := strings.TrimPrefix(rt, "r-")
		json.NewEncoder(w).Encode(map[string]any{
			"id_token": fakeJWT(map[string]any{"email": who + "@example.com",
				"https://api.openai.com/auth": map[string]any{"chatgpt_plan_type": "pro", "chatgpt_account_id": "acct-" + who}}),
			"access_token":  fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Hour).Unix())}),
			"refresh_token": "n-" + who,
		})
	}))
	defer proxy.Close()
	old := codexTokenURL
	t.Cleanup(func() { codexTokenURL = old })
	codexTokenURL = "http://auth.openai.invalid/oauth/token"

	file := `{"OPENAI_API_KEY":null,"auth_mode":"chatgpt","tokens":{"id_token":"x","access_token":"y","refresh_token":"r-a","account_id":"acct-a"}}`
	// no subscription proxy: the refresh goes direct, and dialsOut sends
	// nothing there, so the import fails
	if rs, err := ImportLogins(context.Background(), "codex", []string{file}); err != nil || len(rs) != 1 || rs[0].Status != "failed" {
		t.Fatalf("without a proxy: %+v %v", rs, err)
	}
	if len(dialed()) == 0 {
		t.Fatalf("without a proxy the refresh reached the vendor without a proxy")
	}
	setProxies(t, "codex", proxy.URL, nil)
	rs, err := ImportLogins(context.Background(), "codex", []string{file})
	if err != nil || len(rs) != 1 || rs[0].Status != "added" || rs[0].User != "a@example.com" {
		t.Fatalf("with the subscription's proxy: %+v %v", rs, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(saw) != 1 || !strings.Contains(saw[0], "auth.openai.invalid") {
		t.Fatalf("the subscription's proxy saw %q", saw)
	}
}

// A Google account's import (Gemini CLI's) refreshes its token, asks whose
// it is and finds its project through the subscription's proxy.
func TestImportGeminiGoesThroughTheSubscriptionProxy(t *testing.T) {
	googleSandbox(t, &fakeGoogle{})
	dialed := dialsOut(t)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			io.WriteString(w, `{"access_token":"at-1","expires_in":3600}`)
		case r.URL.Path == "/userinfo":
			json.NewEncoder(w).Encode(map[string]string{"email": "g@x.com"})
		case strings.HasSuffix(r.URL.Path, ":loadCodeAssist"):
			io.WriteString(w, `{"cloudaicompanionProject":"found-proj"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer proxy.Close()
	oldToken, oldProd, oldDaily, oldWho := googleTokenURL, codeAssistProd, codeAssistDaily, googleUserInfoURL
	googleTokenURL, codeAssistProd, codeAssistDaily, googleUserInfoURL = "http://oauth2.googleapis.invalid/token", "http://cloudcode.invalid/prod", "http://cloudcode.invalid/daily", "http://www.googleapis.invalid/userinfo"
	t.Cleanup(func() {
		googleTokenURL, codeAssistProd, codeAssistDaily, googleUserInfoURL = oldToken, oldProd, oldDaily, oldWho
	})
	file := `{"type":"gemini","email":"says-g@x.com","token":{"refresh_token":"1//g"}}`
	if rs, err := ImportGoogleAccounts(context.Background(), "gemini", []string{file}); err != nil || len(rs) != 1 || rs[0].Status != "failed" {
		t.Fatalf("without a proxy: %+v %v", rs, err)
	}
	if len(dialed()) == 0 {
		t.Fatalf("without a proxy the refresh reached the vendor without a proxy")
	}
	setProxies(t, "gemini", proxy.URL, nil)
	rs, err := ImportGoogleAccounts(context.Background(), "gemini", []string{file})
	if err != nil || len(rs) != 1 || rs[0].Status != "added" || rs[0].User != "g@x.com" {
		t.Fatalf("with the subscription's proxy: %+v %v", rs, err)
	}
}

// A Mistral Vibe plan's sign-in is the mistral provider's: its create,
// its background poll and its exchange all go through the provider's
// proxy, as the key's requests will.
func TestMistralSignInGoesThroughTheProvidersProxy(t *testing.T) {
	claudeHome(t)
	f := newFakeMistralConsole(t)
	f.polls = []string{"pending", "completed"}
	const proxy = "http://10.0.0.9:8080"
	setProxies(t, "mistral", proxy, nil)
	old := http.DefaultClient.Transport
	rec := &choiceRecorder{next: rewrite{f.srv}}
	http.DefaultClient.Transport = rec
	t.Cleanup(func() { http.DefaultClient.Transport = old })
	id, _, err := StartMistralSignIn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { CancelMistralSignIn(id) })
	state, why, key := waitMistral(t, id)
	if state != "done" || key == "" || why != "" {
		t.Fatalf("got %q %q %q", state, why, key)
	}
	got := rec.choices()
	if len(got) < 3 {
		t.Fatalf("the sign-in made %d requests, want create, poll and exchange: %q", len(got), got)
	}
	for i, c := range got {
		if c != proxy {
			t.Errorf("request %d went through %q, want the provider's proxy %q", i, c, proxy)
		}
	}
}

// A proxy value that can't be read (written past the editor, or synced
// from another magpie) is nowhere, never direct or the environment's: the
// same for a request's choice and a CLI's env.
func TestUnreadableAccountProxyGoesNowhere(t *testing.T) {
	claudeHome(t)
	setProxies(t, "codex", "", map[string]string{"me@example.com": "http://[::1"})
	if got := ProxyOfLogin("codex", "me@example.com"); got != netproxy.DeadProxy {
		t.Fatalf("ProxyOfLogin %q, want the dead proxy", got)
	}
	p := Provider{ID: "codex", Account: &Account{User: "me@example.com"}}
	if got := p.ProxyChoice(); got != netproxy.DeadProxy {
		t.Fatalf("ProxyChoice %q, want the dead proxy", got)
	}
	env := netproxy.EnvWith(netproxy.Choice(ViaLogin(context.Background(), "codex", "me@example.com")), []string{"PATH=/bin"})
	if got := envValue(env, "HTTPS_PROXY"); got != netproxy.DeadProxy {
		t.Fatalf("CLI env HTTPS_PROXY %q, want the dead proxy", got)
	}
	// the subscription's own, unreadable too
	setProxies(t, "codex", "http://[::1", nil)
	if got := ProxyOf("codex"); got != netproxy.DeadProxy {
		t.Fatalf("ProxyOf %q, want the dead proxy", got)
	}
}

// While whose Claude Code is signed in to can't be told (account discovery
// off, a keychain read refused), what magpie wrote to its settings.json
// stays: clearing it would send Claude Code direct.
func TestClaudeProxyEnvStaysWhenTheSignInIsUnknown(t *testing.T) {
	settingsPath := claudeTwoAccounts(t)
	if err := Save(Provider{ID: "claude", AccountProxies: map[string]string{"b@example.com": "http://10.0.0.9:8080"}}); err != nil {
		t.Fatal(err)
	}
	claudeSwitch(t, "b@example.com")
	if v := claudeEnvOf(t, settingsPath, "HTTPS_PROXY"); v != "http://10.0.0.9:8080" {
		t.Fatalf("HTTPS_PROXY = %q, before discovery off", v)
	}
	if err := settings.Save(settings.Settings{NoAccountDiscovery: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s := settings.Load()
		s.NoAccountDiscovery = false
		_ = settings.Save(s)
	})
	syncClaudeProxyEnvNow()
	if v := claudeEnvOf(t, settingsPath, "HTTPS_PROXY"); v != "http://10.0.0.9:8080" {
		t.Fatalf("HTTPS_PROXY = %q after the sign-in became unknown, want it kept", v)
	}
}

// The Qwen AI platform's sign-in is the provider's: its device code and
// its background poll both go through the provider's proxy.
func TestQianwenSignInGoesThroughTheProvidersProxy(t *testing.T) {
	qianwenHome(t)
	f := newFakeQianwen(t)
	f.polls = 1
	f.last = `{"Data":{"Status":"complete","Credentials":{"AccessToken":"acc1","ExpireTime":"2099-01-02T03:04:05Z","User":{"Id":"u1","Email":"a@example.com","AliyunId":"x"}}},"Success":true}`
	const proxy = "http://10.0.0.9:8080"
	setProxies(t, "qwen-token-plan", proxy, nil)
	old := http.DefaultClient.Transport
	rec := &choiceRecorder{next: old}
	http.DefaultClient.Transport = rec
	t.Cleanup(func() { http.DefaultClient.Transport = old })
	if _, err := StartQianwenSignIn(context.Background(), "qwen-token-plan"); err != nil {
		t.Fatal(err)
	}
	if s, why := waitQianwen(t, "qwen-token-plan"); s != "done" {
		t.Fatalf("%s %s", s, why)
	}
	got := rec.choices()
	if len(got) < 2 {
		t.Fatalf("the sign-in made %d requests, want device code and poll: %q", len(got), got)
	}
	for i, c := range got {
		if c != proxy {
			t.Errorf("request %d went through %q, want the provider's proxy %q", i, c, proxy)
		}
	}
}
