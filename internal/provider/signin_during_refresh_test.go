package provider

// An account signed in to again, or removed, while a refresh of its old
// sign-in is out: a sign-in doesn't wait for the refresh, so what the
// refresh gives back, new tokens or a refusal, is the old sign-in's alone
// and never goes over the new one. Every account here is made up and every
// token endpoint a fake; nothing reaches OpenAI.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// refreshHeld is a fake token endpoint. The first refresh asked of it runs
// during before it is answered, as one that takes a while to come back;
// refused, each is turned down for good.
type refreshHeld struct {
	mu      sync.Mutex
	sent    []string // the refresh tokens it was asked with
	during  func()
	refused bool
}

func (h *refreshHeld) asked() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.sent, ",")
}

func holdRefresh(t *testing.T, refused bool, during func()) *refreshHeld {
	t.Helper()
	h := &refreshHeld{during: during, refused: refused}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rt string
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			var body map[string]string
			json.NewDecoder(r.Body).Decode(&body)
			rt = body["refresh_token"]
		} else {
			rt = r.FormValue("refresh_token")
		}
		h.mu.Lock()
		h.sent = append(h.sent, rt)
		during := h.during
		h.during = nil
		h.mu.Unlock()
		if during != nil {
			during()
		}
		if h.refused {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"access_token":  fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Hour).Unix()), "of": rt}),
			"refresh_token": rt + "-2", "expires_in": 3600, "scope": siwcDirectScope})
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(CodexTokenURLForTest(srv.URL))
	t.Cleanup(SIWCForTest(srv.URL, srv.URL+"/v1"))
	return h
}

// againAccess is the access token of the sign-in made meanwhile, the same
// in this magpie and in another.
var againAccess = fakeJWT(map[string]any{"exp": float64(4102444800), "of": "the new sign-in"})

const againRefresh = "r-again"

func againCodex(user, workspace string) error {
	l, err := codexLogin(fakeJWT(map[string]any{"email": user, "https://api.openai.com/auth": map[string]any{
		"chatgpt_plan_type": "plus", "chatgpt_account_id": workspace}}), againAccess, againRefresh, workspace)
	if err != nil {
		return err
	}
	_, err = addLogin(l)
	return err
}

// savedCodexAccount saves a ChatGPT account beside Codex's own sign-in
// (work@) and switches it on: old@, with access token access and refresh
// token r-old.
func savedCodexAccount(t *testing.T, access string) {
	t.Helper()
	home := signIn(t)
	codexSavedAccount(t, home, "old@example.com", "acct-old", access, "r-old")
	codexSavedAccount(t, home, "work@example.com", "acct-work", fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Hour).Unix()), "who": "work"}), "r-work")
	if err := SetLoginOn("codex", "old@example.com", true); err != nil {
		t.Fatal(err)
	}
}

func codexAuthOf(t *testing.T, user string) codexAuth {
	t.Helper()
	var a codexAuth
	if err := json.Unmarshal(loginOf(t, readLogins(), "codex", user).Auth, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

// A sign-in made while the old one's refresh is out stays: the refresh's
// new tokens are dropped and who asked is served with the new sign-in's
// token.
func TestCodexMainSignInDuringARefreshStays(t *testing.T) {
	savedCodexAccount(t, fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Minute).Unix()), "of": "the old sign-in"}))
	h := holdRefresh(t, false, func() {
		if err := againCodex("old@example.com", "acct-old"); err != nil {
			t.Error(err)
		}
	})
	tok, id, err := renewSavedLogin(context.Background(), "codex", "old@example.com", false)
	if err != nil {
		t.Fatalf("renew: %v", err)
	}
	if tok != againAccess || id != "acct-old" {
		t.Errorf("served with %q of %q, want the new sign-in", tok, id)
	}
	if got := codexAuthOf(t, "old@example.com").Tokens.RefreshToken; got != "r-again" {
		t.Errorf("the account has refresh token %q: the new sign-in is lost", got)
	}
	if h.asked() != "r-old" {
		t.Errorf("refreshes asked with %q, want r-old alone", h.asked())
	}
}

// The same when the refresh is refused: the new sign-in is not marked
// lapsed, and its token is the answer.
func TestCodexMainSignInDuringARefusedRefreshStays(t *testing.T) {
	savedCodexAccount(t, fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Minute).Unix()), "of": "the old sign-in"}))
	holdRefresh(t, true, func() {
		if err := againCodex("old@example.com", "acct-old"); err != nil {
			t.Error(err)
		}
	})
	tok, id, err := renewSavedLogin(context.Background(), "codex", "old@example.com", false)
	if err != nil {
		t.Fatalf("renew: %v", err)
	}
	if tok != againAccess || id != "acct-old" {
		t.Errorf("served with %q of %q, want the new sign-in", tok, id)
	}
	l := loginOf(t, readLogins(), "codex", "old@example.com")
	if l.Lapsed != "" {
		t.Errorf("the new sign-in was marked lapsed: %q", l.Lapsed)
	}
	if got := codexAuthOf(t, "old@example.com").Tokens.RefreshToken; got != "r-again" {
		t.Errorf("the account has refresh token %q: the new sign-in is lost", got)
	}
}

// An account removed while its refresh is out stays removed: what came
// back is dropped, and the token in hand still serves the one request.
func TestCodexMainRemovedDuringARefreshStaysRemoved(t *testing.T) {
	savedCodexAccount(t, fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Minute).Unix()), "of": "the old sign-in"}))
	holdRefresh(t, false, func() {
		if err := ForgetLogin("codex", "old@example.com"); err != nil {
			t.Error(err)
		}
	})
	tok, _, err := renewSavedLogin(context.Background(), "codex", "old@example.com", false)
	if err != nil || tok == "" {
		t.Fatalf("renew: %q (%v)", tok, err)
	}
	for _, l := range readLogins() {
		if l.Agent == "codex" && l.User == "old@example.com" {
			t.Fatalf("the removed account is back: %+v", l)
		}
	}
}

// A refusal of the sign-in the account still has marks it lapsed as
// before: the old sign-in is gone and has to be made again.
func TestCodexMainRefusedRefreshStillMarksTheAccount(t *testing.T) {
	savedCodexAccount(t, fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Minute).Unix()), "of": "the old sign-in"}))
	holdRefresh(t, true, nil)
	if _, _, err := renewSavedLogin(context.Background(), "codex", "old@example.com", false); err == nil {
		t.Fatal("no error from a refused refresh")
	}
	if l := loginOf(t, readLogins(), "codex", "old@example.com"); l.Lapsed == "" {
		t.Error("a refusal of the sign-in the account still has marked nothing")
	}
}

// The ChatGPT API's own sign-in: signed in to again while the refresh of
// its old sign-in is out, the account keeps the new sign-in, whatever
// comes back, and the request goes with it.
func TestCodexMainChatGPTAPISignInDuringARefreshStays(t *testing.T) {
	const api = "api@example.com"
	for _, refused := range []bool{false, true} {
		name := "refreshed"
		if refused {
			name = "refused"
		}
		t.Run(name, func(t *testing.T) {
			signIn(t)
			auth, _ := json.Marshal(siwcCreds{ClientID: "c", HostID: "h", Email: api, Access: "at-old", Refresh: "r-api", Expires: time.Now().Add(time.Second)})
			if err := writeLogins([]savedLogin{{Agent: ChatGPTAPIID, User: api, Auth: auth}}); err != nil {
				t.Fatal(err)
			}
			holdRefresh(t, refused, func() {
				auth, _ := json.Marshal(siwcCreds{ClientID: "c", HostID: "h", Email: api, Access: againAccess, Refresh: againRefresh, Expires: time.Now().Add(time.Hour)})
				if err := addSideLogin(savedLogin{Agent: ChatGPTAPIID, User: api, Auth: auth}, "", func(savedLogin) {}); err != nil {
					t.Error(err)
				}
			})
			c, err := siwcFresh(context.Background(), api, false)
			if err != nil || c.Access != againAccess {
				t.Fatalf("the request goes with %q (%v), not the new sign-in", c.Access, err)
			}
			for _, l := range readLogins() {
				if l.Agent == ChatGPTAPIID && l.User == api {
					got, _ := siwcSaved(l)
					if got.Refresh != againRefresh || l.Lapsed != "" {
						t.Fatalf("the account has refresh token %q, lapsed %q: the new sign-in is lost", got.Refresh, l.Lapsed)
					}
				}
			}
		})
	}
}

// An account kept by an access token alone, whose token ran out and was
// brought in again meanwhile, isn't marked for the one before.
func TestCodexMainAccessOnlyLapseIsOfItsToken(t *testing.T) {
	savedCodexAccount(t, fakeJWT(map[string]any{"exp": float64(time.Now().Add(-time.Minute).Unix()), "of": "the old sign-in"}))
	var before codexAuth
	if err := json.Unmarshal(loginOf(t, readLogins(), "codex", "old@example.com").Auth, &before); err != nil {
		t.Fatal(err)
	}
	if err := againCodex("old@example.com", "acct-old"); err != nil {
		t.Fatal(err)
	}
	if tok, _, err := accessOnlyToken("old@example.com", "", before, "acct-old", false, ""); err == nil {
		t.Fatalf("a token that ran out is given: %q", tok)
	}
	if l := loginOf(t, readLogins(), "codex", "old@example.com"); l.Lapsed != "" {
		t.Fatalf("the token brought in since is said expired: %q", l.Lapsed)
	}
}

// Two requests that find one account's token turned down refresh it once:
// its refresh token is spent by the first, and the second goes with what
// that one got.
func TestCodexMainTwoRefreshesOfOneAccountAskOnce(t *testing.T) {
	due := fakeJWT(map[string]any{"exp": float64(time.Now().Add(time.Minute).Unix()), "of": "the old sign-in"})
	savedCodexAccount(t, due)
	renew := func() (string, error) {
		tok, _, err := renewSavedLoginFrom(context.Background(), "codex", "old@example.com", due)
		return tok, err
	}
	type answer struct {
		tok string
		err error
	}
	second := make(chan answer, 1)
	h := holdRefresh(t, false, func() {
		go func() { tok, err := renew(); second <- answer{tok, err} }()
		time.Sleep(100 * time.Millisecond) // time for it to ask as well, were it let to
	})
	tok, err := renew()
	if err != nil {
		t.Fatal(err)
	}
	two := <-second
	if two.err != nil || two.tok != tok {
		t.Errorf("the second goes with %q (%v), the first with %q", two.tok, two.err, tok)
	}
	if got := codexAuthOf(t, "old@example.com").Tokens.RefreshToken; got != "r-old-2" {
		t.Errorf("the account has refresh token %q", got)
	}
	if got := h.asked(); got != "r-old" {
		t.Errorf("refreshed with %s, want r-old once", got)
	}
}
