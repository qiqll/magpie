package provider

// Adding a subscription from magpie itself. magpie runs the vendor's own
// browser sign-in — the one `codex login` runs, with its OAuth client —
// takes the tokens at a callback on this machine, and keeps the account
// with the others in logins.json. A Claude account is signed in by Claude
// Code itself (claude_signin.go). An agent that has no
// account yet is signed in to it straight away; otherwise it stays one
// click away, beside the rest.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/yetone/magpie/internal/netproxy"
	"github.com/yetone/magpie/internal/redact"
	"github.com/yetone/magpie/internal/settings"
)

// The vendors' sign-in pages; vars so tests can point them elsewhere.
var (
	codexAuthorizeURL = "https://auth.openai.com/oauth/authorize"
	// codexCallbackAddr is fixed: OpenAI only sends Codex's client back to
	// port 1455.
	codexCallbackAddr = "127.0.0.1:1455"
)

const codexScopes = "openid profile email offline_access api.connectors.read api.connectors.invoke"

// signInTimeout is how long a sign-in waits for the browser.
var signInTimeout = 10 * time.Minute

// devicePollFloor is the least a device sign-in (Copilot, Factory, ZCode)
// waits between asking whether the user is done, whatever interval the
// vendor gave, 0 among them. A var: the tests' fakes give 0, and a second
// for each of their polls was most of their time (#2051).
var devicePollFloor = time.Second

// devicePoll is the wait between a device sign-in's polls for a vendor's
// interval in seconds.
func devicePoll(seconds int) time.Duration {
	return max(time.Duration(seconds)*time.Second, devicePollFloor)
}

// SignInState is where a sign-in stands, for the window to show.
type SignInState struct {
	ID            string `json:"id"`
	Agent         string `json:"agent"`
	URL           string `json:"url"`                     // the vendor's page, to open or copy
	Code          string `json:"code,omitempty"`          // what to type there, for a device code
	State         string `json:"state"`                   // installing, waiting, done, failed or canceled
	PasteCallback bool   `json:"pasteCallback,omitempty"` // a callback URL can also finish this sign-in
	// PasteCode is a plugin's sign-in finished by the code its page shows
	PasteCode bool `json:"pasteCode,omitempty"`
	// PasteKey is a sign-in an API key made on KeysURL also finishes
	// (Command Code's, whose page posts its key where a pasted address
	// can't carry it)
	PasteKey     bool   `json:"pasteKey,omitempty"`
	KeysURL      string `json:"keysURL,omitempty"`
	Instructions string `json:"instructions,omitempty"` // a plugin's words for its page
	// Opened is a page the plugin's own CLI opened already (Grok Build's
	// `grok login`), shown but not opened a second time
	Opened bool `json:"opened,omitempty"`
	// Installing is the CLI being installed before the sign-in can start
	Installing string `json:"installing,omitempty"`
	User       string `json:"user,omitempty"`  // the account, once done
	Plan       string `json:"plan,omitempty"`  //
	Using      bool   `json:"using,omitempty"` // the agent was signed in to it too
	// Again is an account listed already: its sign-in was renewed rather
	// than a new account added (#413)
	Again bool `json:"again,omitempty"`
	// For is the account the sign-in was started for again, when the one
	// signed in to is another: that one still has to be signed in again
	For   string `json:"for,omitempty"`
	Error string `json:"error,omitempty"`
	// CallbackBlocked says why the port the browser is sent back to
	// couldn't be opened: "reserved" (Windows keeps it for Hyper-V, WSL or
	// Docker) or "busy" (another program has it). The sign-in goes on
	// without it, finished by the address its page ends on, pasted (#1782).
	CallbackBlocked string `json:"callbackBlocked,omitempty"`
	CallbackPort    int    `json:"callbackPort,omitempty"`
	// Proxy is the one the sign-in goes through ("" the global one,
	// "direct" none): the one the account's requests will (#1663)
	Proxy string `json:"proxy,omitempty"`
	// ProxyUsed is the proxy its CLI was given and where that came from,
	// said once it failed (Claude Code's `claude auth login`, T-103)
	ProxyUsed *SignInProxy `json:"proxyUsed,omitempty"`
	// ProxyFixed is a sign-in waiting that can't take another proxy as its
	// address is pasted (SubmitSignInCallbackThrough): only starting it
	// again through one reaches it
	ProxyFixed bool `json:"proxyFixed,omitempty"`
	// SaidKey is the i18n.js key of the sentence Error says in place of a
	// reason that may hold the sign-in's code or key (Said), SaidStatus the
	// vendor's HTTP status it fills in
	SaidKey    string `json:"said,omitempty"`
	SaidStatus int    `json:"status,omitempty"`
	// status is the vendor's HTTP status a sign-in failed on, for the log
	// (failedWith); 0 for none known
	status int
	// secrets are what the user gave the sign-in, never said back (Said)
	secrets SignInSecrets
}

type signInFlow struct {
	mu       sync.Mutex
	st       SignInState
	verifier string
	state    string
	redirect string
	srv      *http.Server
	stop     func()           // ends an agent's own login command, when that is the sign-in
	site     string           // where to sign in, for an agent with more than one (ZCode: "zai" or "bigmodel")
	plugin   string           // a plugin's sign-in session, finished with the code pasted back
	claude   *claudeCLISignIn // Claude Code's own sign-in, run by magpie
	// pluginPorts are where a plugin's browser sign-in comes back to on
	// this machine, for its address pasted (pluginsignin_paste.go)
	pluginPorts []string
	// pluginKey is a plugin's browser sign-in also finished by a key made
	// on KeysURL and pasted: its provider and "api" method, as the plugin
	// lists it (pluginsignin_paste.go)
	pluginKey *pluginKeyWay

	// nonce and hostID are a ChatGPT API sign-in's: what its ID token must
	// carry, and this machine's id it registers magpie for (chatgpt_api.go)
	nonce, hostID string
	// clientID and subject are the account a ChatGPT API sign-in signs in
	// to again: the client id OpenAI issued it, and who it is
	clientID, subject string
	// claimed is a callback being traded for the account: the browser's own
	// or a pasted address, whichever came first
	claimed bool
	// finished is an outcome being recorded: the first finish's, which for a
	// sign-in done reads as done once the account is shown again
	finished bool
	// kept is the account stored (keep): a cancel after it is too late
	kept bool
	// trade gives up on a pasted code or key being traded with a plugin
	// (trading), once the sign-in ends otherwise: the plugin's host
	// drops what it answers after, nothing saved (T-262)
	trade context.CancelFunc
	done  chan struct{}

	// proxy is the one the sign-in's requests go through, as netproxy.With
	// takes it: the one the account's will go through once it is signed in
	// (ProxyOfLogin), or the one picked for it (chosen), which is kept as
	// the account's once it is done (#1663)
	proxy  string
	chosen bool
	// ctrEnv are the settings a Claude account's sign-in in a container
	// names for it (TZ, LANG from the page), kept with the account once it
	// is signed in (claudeCtrTake), so its container has the same
	ctrEnv map[string]string
	// repicked is a proxy picked as the address or code was pasted
	// (repick), after the sign-in started through another
	repicked bool
	// held is a proxy held to public addresses while the sign-in goes
	// through it (SignInOptions.PublicOnly, HoldSignInPublic)
	held string
	// proxyFrom is whose proxy is: "picked", "account", "subscription",
	// or "" for the global one
	proxyFrom string
	// used is the proxy the sign-in's CLI was given (SignInState.ProxyUsed)
	used *SignInProxy
	// user is the account signed in to again, "" for a new one
	user string
	// listed are the agent's accounts (accountKey) when the sign-in
	// started: one done on one of them is Again; lapsed those of them
	// that had to be signed in again
	listed, lapsed []string
	// ofPlugin is a plugin's sign-in, whose account its own lapse says
	// is signed in again (clearPluginLapse)
	ofPlugin bool
	// pluginWay is the way an area's plugin sign-in was offered by
	// (SignInOptions.PluginWay)
	pluginWay string
	// conflicted is SignInOptions.Conflicted
	conflicted func()
	// secrets are what the user gave the sign-in (a plugin's answers, a
	// code or address pasted), which its state never says back
	secrets SignInSecrets
	// said is what the log has beyond a failure's reason: how Claude
	// Code's `claude auth login` ended and what it printed, its lines that
	// may hold a code left out (claudeSaidSafe)
	said string
	// area and onDone are SignInOptions' Area and Done; over is set once
	// the sign-in ended, read under signIns' lock (reserveSignIn), and
	// ended is when (UnixNano), which keeps an area's for its console
	area   bool
	onDone func(SignInState) SignInState
	over   atomic.Bool
	ended  atomic.Int64
}

// SignInOptions are a sign-in's choices beyond its subscription.
type SignInOptions struct {
	Site string // where to sign in, for one with more than one (StartSignInAt)
	// Proxy is the one to sign in through, as netproxy.With takes it ("" the
	// global one, "direct" none, or its address); nil for the one the
	// account's requests would go through. Picked, it is kept as the
	// account's own once the sign-in is done; an area's is not (T-212):
	// its Done puts it on as the area's, and an account that isn't the
	// area's keeps the proxy it had.
	Proxy *string
	// User is the account signed in to again, for the proxy it goes through
	User string
	// CtrEnv are the settings a Claude account's sign-in in a container
	// names for it (TZ, LANG): its container's, and kept with its
	// accounts.<email> entry when the sign-in is done
	CtrEnv map[string]string
	// PublicOnly holds the picked Proxy to public addresses on every
	// connection the sign-in makes through it, whatever ips.json says
	// then (netproxy.WithPublicOnly): an area's own proxy, which the area
	// may take out of ips.json while the sign-in runs (T-212)
	PublicOnly bool
	// Area is a sign-in an area's admin started (signin_area.go): it
	// starts only while no other sign-in to its agent is under way and
	// never cancels one, an owner's started after replaces it, the agent
	// itself is never signed in to its account, and Done is told how it
	// ended before anyone else.
	Area bool
	// Done, when set, sees a sign-in that is done before it reads as
	// such, and may say it ended otherwise (its account claimed by
	// another area: "conflict").
	Done func(SignInState) SignInState
	// PluginWay is the way an area's plugin sign-in was offered by
	// (T-209): "device", "paste-url", "paste-code" or "paste-key". One
	// that comes out another way fails with ErrPluginWayChanged.
	PluginWay string
	// Conflicted, when set, is told of an area's plugin sign-in that ended
	// on an account magpie has (plugin.ErrKnown), as it ends: the area's
	// conflicts are counted where they are decided, not by a reply's 409
	Conflicted func()
}

// via is ctx for the sign-in's requests: through its proxy, so the vendor
// sees an account signed in from where its requests will come from, not
// signed in through the global proxy and used through its own (#1663).
// It carries the sign-in too, for keepLogin.
func (s *signInFlow) via(ctx context.Context) context.Context {
	s.mu.Lock()
	proxy, held := s.proxy, s.held
	s.mu.Unlock()
	if held != "" && proxy == held {
		ctx = netproxy.WithPublicOnly(ctx)
	}
	return context.WithValue(netproxy.With(ctx, proxy), signInKey{}, s)
}

// proxyFixed is a sign-in whose proxy was handed, as it started, to what
// trades its address for the account: Claude Code's `claude auth login`
// (its *_PROXY), a plugin's own callback server waiting already, or an
// agent's CLI or device sign-in, which takes no address pasted. A proxy
// picked later only reaches it by starting it again. Those traded by
// magpie as the address comes take one: a browser sign-in's callback
// (srv), a plugin's pasted code or key. Called with s.mu held.
func (s *signInFlow) proxyFixed() bool {
	if s.claude != nil || s.pluginPorts != nil {
		return true
	}
	return s.plugin == "" && s.pluginKey == nil && s.srv == nil
}

// repick has the rest of the sign-in go through proxy (T-110), picked as
// its address is pasted; the same proxy as now changes nothing. undo puts
// back the proxy it had, for a paste that wasn't taken: the browser's own
// callback, or a right paste later, then goes as it would have, and a
// proxy never used isn't kept as the account's.
func (s *signInFlow) repick(proxy string) (undo func(), err error) {
	p := strings.TrimSpace(proxy)
	if err := settings.CheckProxy(p); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p == s.proxy {
		return func() {}, nil
	}
	if s.proxyFixed() {
		return nil, ErrProxyFixed
	}
	if s.st.State != "waiting" || s.claimed {
		return nil, errors.New("this sign-in is over or already finishing; start it again if it doesn't end")
	}
	was, chosen, repicked, from := s.proxy, s.chosen, s.repicked, s.proxyFrom
	undo = func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.st.State == "waiting" && !s.claimed && s.proxy == p {
			s.proxy, s.chosen, s.repicked, s.proxyFrom, s.st.Proxy = was, chosen, repicked, from, was
		}
	}
	s.proxy, s.chosen, s.repicked, s.proxyFrom = p, true, true, ""
	if p != "" {
		s.proxyFrom = "picked"
	}
	s.st.Proxy = p
	return undo, nil
}

// ErrProxyFixed is another proxy picked for a sign-in that can't take one
// once it started (proxyFixed).
var ErrProxyFixed = errors.New("this sign-in keeps the proxy it started through; to finish it through another, start it again through that one")

type signInKey struct{}

// errSignInOver is a sign-in's account not kept: it was canceled, or
// finished otherwise, while its token was being fetched (#2054).
var errSignInOver = errors.New("the sign-in was canceled; start it again")

// keepLogin stores the account a sign-in signed in to, store being the
// write, only while the sign-in ctx carries (via) is live. Every sign-in's
// write of its account goes through here or keep, so one the user canceled
// while its token was being fetched adds no account and replaces no
// tokens. Outside a sign-in it is store.
func keepLogin(ctx context.Context, store func() error) error {
	if s, ok := ctx.Value(signInKey{}).(*signInFlow); ok {
		return s.keep(store)
	}
	return store()
}

// keep runs store under the flow's lock unless the flow is over. Cancel
// takes the same lock (finish), so either the cancel comes first and
// nothing is written, or the account is kept and the cancel is too late:
// the sign-in then goes on to read as done, as the account is listed.
func (s *signInFlow) keep(store func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished {
		return errSignInOver
	}
	if err := store(); err != nil {
		return err
	}
	s.kept = true
	return nil
}

// pickProxy sets the proxy a sign-in to agent goes through, and notes the
// accounts it has listed already.
func (s *signInFlow) pickProxy(agent string, o SignInOptions) error {
	s.user = strings.TrimSpace(o.User)
	s.ctrEnv = o.CtrEnv
	s.proxy, s.proxyFrom = proxyOfLoginFrom(agent, s.user)
	for _, l := range Logins(agent) {
		s.listed = append(s.listed, accountKey(l.User))
		if l.Lapsed != "" {
			s.lapsed = append(s.lapsed, accountKey(l.User))
		}
	}
	if o.Proxy == nil {
		return nil
	}
	p := strings.TrimSpace(*o.Proxy)
	if err := settings.CheckProxy(p); err != nil {
		return err
	}
	// "" picked is the global one, said as that
	s.proxy, s.chosen, s.proxyFrom = p, true, ""
	if p != "" {
		s.proxyFrom = "picked"
	}
	return nil
}

// SignInProxy is the proxy a sign-in's CLI was given: Proxy as Redact
// shows it ("" for none), From where it came from: "picked" (in the
// sign-in), "account", "subscription", "settings" (the global one),
// "environment" (magpie's own *_PROXY), "system", "shell", "gone" (a
// saved proxy that isn't there, so the CLI reached nothing), "direct", "none" or
// "invalid" (one that can't be read, so the CLI kept magpie's own
// environment).
type SignInProxy struct {
	Proxy string `json:"proxy"`
	From  string `json:"from"`
}

// signInProxyUsed is what the CLI is given of env with the sign-in's
// proxy (netproxy.EnvSaid), its own one named by whose it is.
func (s *signInFlow) signInProxyUsed(env []string) *SignInProxy {
	p, from := netproxy.EnvSaid(s.proxy, env)
	if from == "own" || (from == "direct" && s.proxyFrom != "") {
		from = s.proxyFrom
	}
	return &SignInProxy{Proxy: p, From: from}
}

// logText is u for the log.
func (u *SignInProxy) logText() string {
	if u.Proxy == "" {
		return "given no proxy (" + u.From + ")"
	}
	return "given the proxy " + u.Proxy + " (" + u.From + ")"
}

// SignInProxyError is a sign-in that couldn't start, with the proxy its
// CLI was given, for the page to say beside why.
type SignInProxyError struct {
	Err  error
	Used SignInProxy
}

func (e *SignInProxyError) Error() string { return e.Err.Error() }
func (e *SignInProxyError) Unwrap() error { return e.Err }

var signIns = struct {
	sync.Mutex
	m map[string]*signInFlow
	// starting are sign-ins reserved and not yet listed (reserveSignIn)
	starting map[*signInFlow]bool
}{m: map[string]*signInFlow{}, starting: map[*signInFlow]bool{}}

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// StartSignIn begins adding an account to an agent: open the returned URL
// in a browser and the rest happens on its own; SignInStatus follows it.
//
// An agent signed in with a CLI that isn't installed has it installed first:
// the sign-in is then "installing", and gets its URL when that is done.
func StartSignIn(agent string) (SignInState, error) {
	// "zcode:bigmodel" is ZCode signed in on BigModel (智谱)
	agent, site, _ := strings.Cut(agent, ":")
	return StartSignInAt(agent, site)
}

// StartSignInAt is StartSignIn on one of the sites an agent signs in on:
// ZCode's "zai" (the default) or "bigmodel".
func StartSignInAt(agent, site string) (SignInState, error) {
	return StartSignInWith(agent, SignInOptions{Site: site})
}

// StartSignInWith is StartSignIn with the sign-in's choices: its site and
// the proxy it goes through.
func StartSignInWith(agent string, o SignInOptions) (SignInState, error) {
	s := &signInFlow{verifier: randomToken(48), state: randomToken(24), done: make(chan struct{}), site: o.Site}
	s.st = SignInState{ID: randomToken(9), Agent: agent, State: "waiting"}
	if err := reserveSignIn(s, o); err != nil {
		return SignInState{}, err
	}
	logSignIn(SignInState{ID: s.st.ID, Agent: agent, User: strings.TrimSpace(o.User)}, "started", 0, "")
	// one that couldn't start ends here, logged as failed by finish
	failed := func(err error) (SignInState, error) {
		s.finish(failedWith(err))
		s.mu.Lock()
		used := s.used
		s.mu.Unlock()
		if used != nil {
			err = &SignInProxyError{Err: err, Used: *used}
		}
		return SignInState{}, err
	}
	if settings.AccountDiscoveryOff() {
		return failed(errAccountDiscoveryOff)
	}
	// one moved onto its plugin signs in there: an account signed in to
	// here would be the built-in's, which nothing serves now
	if PluginServes(agent) {
		return failed(fmt.Errorf("%s runs on its plugin: sign in through the plugin (magpie plugin login %s)", agent, agent))
	}
	if err := s.pickProxy(agent, o); err != nil {
		return failed(err)
	}
	s.st.Proxy = s.proxy
	if o.PublicOnly && o.Proxy != nil {
		s.held = s.proxy
	}
	cli, install := missingCLI(agent)
	var installing context.Context
	if install {
		s.st.State, s.st.Installing = "installing", cli.Name
		// canceling the sign-in stops the installer
		installing, s.stop = context.WithCancel(context.Background())
	} else if err := s.begin(); err != nil {
		return failed(err)
	}
	timeout := signInTimeout
	if install {
		timeout += installTimeout
	}
	go func() {
		select {
		case <-s.done:
		case <-time.After(timeout):
			s.finish(SignInState{State: "failed", Error: "the sign-in timed out; start it again"})
		}
	}()

	replaceSignIns(s)
	if install {
		go s.installThenBegin(installing, cli)
	}
	return s.status(), nil
}

// areaSignInKept is how long an area's sign-in that ended is still read
// (SignInStatus) after another to its agent started: its console polls,
// and one that started as it ended (an area waiting for ErrSignInBusy to
// clear) would otherwise leave it reading "not found" for an account its
// area got.
const areaSignInKept = 10 * time.Minute

// replaceSignIns lists s, the one sign-in of its agent at a time: a newer
// one replaces the older, which is canceled once signIns is let go, as
// finish logs and the log's writer can block.
func replaceSignIns(s *signInFlow) {
	var old []*signInFlow
	signIns.Lock()
	delete(signIns.starting, s)
	// an area's that another started beside (one of the owner's, between
	// its reservation and now) gives way to it: it never cancels another
	yield := s.area && liveBeside(s)
	for id, o := range signIns.m {
		if o.st.Agent != s.st.Agent || o == s {
			continue
		}
		switch {
		case o.over.Load() && o.area:
			// an area's that ended is kept a while, for its console to
			// read how it ended, and not till magpie quits
			if time.Since(time.Unix(0, o.ended.Load())) > areaSignInKept {
				delete(signIns.m, id)
			}
		case !s.area:
			// the owner's replaces every other, an area's included; an
			// area's stays listed, canceled, for its console to read
			old = append(old, o)
			if !o.area {
				delete(signIns.m, id)
			}
		}
	}
	signIns.m[s.st.ID] = s
	signIns.Unlock()
	for _, o := range old {
		o.finish(SignInState{State: "canceled"})
	}
	if yield {
		s.finish(SignInState{State: "canceled", Error: ErrSignInBusy.Error()})
	}
}

// installThenBegin installs the CLI the sign-in needs, then starts it.
func (s *signInFlow) installThenBegin(ctx context.Context, cli agentCLI) {
	err := installCLI(ctx, cli)
	s.mu.Lock()
	s.stop = nil
	s.mu.Unlock()
	if err == nil {
		forgetAccountCaches()
		err = s.begin()
	}
	if err != nil {
		s.finish(failedWith(err))
		return
	}
	s.mu.Lock()
	if s.st.State == "installing" {
		s.st.State, s.st.Installing = "waiting", ""
		s.mu.Unlock()
		return
	}
	// canceled while it began: let go of what it started
	stop, srv := s.stop, s.srv
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
	if srv != nil {
		_ = srv.Close()
	}
}

// begin starts the vendor's sign-in: the URL to open, and whatever waits
// for the browser to come back.
func (s *signInFlow) begin() error {
	agent := s.st.Agent
	sum := sha256.Sum256([]byte(s.verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	var ln net.Listener
	var err error
	// blocked is a callback port that couldn't be opened: the sign-in waits
	// for its address, pasted, instead of for the browser
	blocked := ""
	q := url.Values{}
	switch agent {
	case "claude":
		// Claude Code's own `claude auth login`: magpie makes no part of it
		if err := startClaudeSignIn(s); err != nil {
			return err
		}
	case "codex":
		if s.site == CodexDeviceSite {
			// a code entered on ChatGPT's device page: nothing comes back
			// to this computer (codex_device_signin.go)
			return startCodexDeviceSignIn(s)
		}
		// ChatGPT sends the browser back only to this one port. One that
		// can't be had (Windows reserves it, or another program holds it)
		// doesn't stop the sign-in: the page the browser ends on has the
		// code in its address, and that address pasted finishes it (#1782)
		if ln, err = listenCodexCallback(); err != nil {
			blocked = callbackBlocked(err, runtime.GOOS)
		}
		_, port, _ := net.SplitHostPort(codexCallbackAddr)
		s.redirect = "http://localhost:" + port + "/auth/callback"
		q.Set("response_type", "code")
		q.Set("client_id", codexClientID)
		q.Set("redirect_uri", s.redirect)
		q.Set("scope", codexScopes)
		q.Set("code_challenge", challenge)
		q.Set("code_challenge_method", "S256")
		q.Set("id_token_add_organizations", "true")
		q.Set("codex_cli_simplified_flow", "true")
		q.Set("state", s.state)
		q.Set("originator", "codex_cli_rs")
		s.st.URL = codexAuthorizeURL + "?" + q.Encode()
	case ChatGPTAPIID:
		// OpenAI's Sign in with ChatGPT, which registers magpie on the way
		if s.hostID, err = siwcHostID(); err != nil {
			return err
		}
		if ln, err = listenSIWCCallback(); err != nil {
			return err
		}
		s.redirect = fmt.Sprintf("http://127.0.0.1:%d/auth/callback", ln.Addr().(*net.TCPAddr).Port)
		s.nonce = randomToken(24)
		// an account signed in to again goes with the client OpenAI
		// issued it, not a new registration
		var again siwcCreds
		if s.user != "" {
			again, _ = siwcLookup(s.user)
		}
		s.mu.Lock()
		s.clientID, s.subject = again.ClientID, again.Subject
		s.st.URL = siwcAuthorize(s.redirect, s.state, s.nonce, challenge, s.hostID, again)
		s.mu.Unlock()
	case "copilot":
		// GitHub's device code, as Copilot's editors sign in
		if err := startCopilotSignIn(s); err != nil {
			return err
		}
	case "gemini", "antigravity":
		// Google's sign-in, under the app's own OAuth client
		app, _ := googleAppOf(agent)
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			return err
		}
		startGoogleSignIn(s, app, ln.Addr().(*net.TCPAddr).Port, challenge)
	default:
		return fmt.Errorf("magpie can't sign in to %s accounts", agent)
	}

	if ln != nil || blocked != "" {
		mux := http.NewServeMux()
		mux.HandleFunc("/", s.callback)
		srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		s.mu.Lock()
		s.srv = srv
		// a browser that can't reach this port (magpie on a server, in
		// Docker) ends on a page that won't load: its address finishes it
		s.st.PasteCallback = true
		if blocked != "" {
			s.st.CallbackBlocked = blocked
			if u, err := url.Parse(s.redirect); err == nil {
				s.st.CallbackPort, _ = strconv.Atoi(u.Port())
			}
		}
		s.mu.Unlock()
		if ln != nil {
			go func() { _ = srv.Serve(ln) }()
		}
	}
	return nil
}

// callbackBlocked names why a callback port couldn't be listened on, as
// SignInState.CallbackBlocked says it. Windows refuses a port in a range it
// has excluded for Hyper-V, WSL or Docker with WSAEACCES (10013), though no
// program has it ("netsh interface ipv4 show excludedportrange
// protocol=tcp" lists the ranges).
func callbackBlocked(err error, goos string) string {
	var errno syscall.Errno
	if goos == "windows" && errors.As(err, &errno) && errno == 10013 {
		return "reserved"
	}
	return "busy"
}

// listenCodexCallback takes Codex's callback port. A `codex login` left
// waiting there is asked to stop first, the way Codex itself does it.
func listenCodexCallback() (net.Listener, error) {
	var err error
	for i := 0; i < 10; i++ {
		var ln net.Listener
		ln, err = net.Listen("tcp", codexCallbackAddr)
		if err == nil {
			return ln, nil
		}
		if i == 0 {
			c := http.Client{Timeout: 2 * time.Second}
			if resp, err := c.Get("http://" + codexCallbackAddr + "/cancel"); err == nil {
				resp.Body.Close()
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil, err
}

// SignInStatus reports on a sign-in StartSignIn began.
func SignInStatus(id string) (SignInState, bool) {
	signIns.Lock()
	s, ok := signIns.m[id]
	signIns.Unlock()
	if !ok {
		return SignInState{}, false
	}
	return s.status(), true
}

// CancelSignIn stops waiting for the browser.
func CancelSignIn(id string) {
	signIns.Lock()
	s, ok := signIns.m[id]
	signIns.Unlock()
	if ok {
		s.finish(SignInState{State: "canceled"})
	}
}

// HoldSignInPublic has the sign-in id hold proxy to public addresses
// whenever it goes through it (SignInOptions.PublicOnly): one an area
// picks as the address is pasted, given before the paste.
func HoldSignInPublic(id, proxy string) {
	signIns.Lock()
	s, ok := signIns.m[id]
	signIns.Unlock()
	if !ok {
		return
	}
	s.mu.Lock()
	s.held = strings.TrimSpace(proxy)
	s.mu.Unlock()
}

// SubmitSignInCallback finishes a browser sign-in whose callback could not
// reach this machine — the address the browser ended on, pasted — or a
// plugin's with the code its page showed. nil is the paste taken: how the
// sign-in ended (done, or an area's conflict) is its SignInStatus.
func SubmitSignInCallback(id, raw string) error {
	return SubmitSignInCallbackThrough(id, raw, nil)
}

// SubmitSignInCallbackThrough is SubmitSignInCallback with the address
// traded for the account through proxy (as SignInOptions.Proxy takes it),
// when it isn't nil: the proxy picked as the address is pasted (T-110), so
// an account is added through its own proxy without the global one
// changed. Picked, it is kept as the account's once the sign-in is done,
// as one picked to start it is. A sign-in whose requests went out before
// the paste through its proxy can't take another (ProxyFixed).
func SubmitSignInCallbackThrough(id, raw string, proxy *string) error {
	signIns.Lock()
	s, ok := signIns.m[id]
	signIns.Unlock()
	if !ok {
		return errors.New("no such sign-in")
	}
	undo := func() {}
	if proxy != nil {
		var err error
		if undo, err = s.repick(*proxy); err != nil {
			return err
		}
	}
	s.give(PastedSecrets(raw))
	var err error
	switch {
	case s.plugin != "":
		err = s.pluginCode(raw)
	case s.pluginPorts != nil:
		err = s.pluginCallback(raw)
	case s.pluginKey != nil:
		err = s.pastedPluginKey(raw)
	case s.claude != nil:
		err = s.claudePaste(raw)
	default:
		err = s.pastedCallback(raw)
	}
	logPasteRefused(s, raw, err)
	if err != nil {
		undo()
		// the page says it with all the sign-in was given left out
		err = heldErr{err, s.status().secrets}
	}
	return err
}

// logPasteRefused logs why what was pasted didn't finish a sign-in still
// waiting, which the window shows only until it is closed; a sign-in it
// ended is logged by finish. What was pasted isn't logged: it carries the
// sign-in's code or key, and it is cut out of the error too.
func logPasteRefused(s *signInFlow, raw string, err error) {
	if st := s.status(); err != nil && st.State == "waiting" {
		why := err.Error()
		if raw = strings.TrimSpace(raw); raw != "" {
			why = strings.ReplaceAll(why, raw, "…")
		}
		log.Print(signInLine(SignInState{ID: st.ID, Agent: st.Agent}, "paste refused", 0) + ": what was pasted wasn't taken: " + logReason(why))
	}
}

// logText is text from outside magpie (a vendor, a plugin, a page) as one
// line of the log: quoted, so it can't start a line of its own, and cut
// at logTextMost bytes.
func logText(s string) string {
	if len(s) > logTextMost {
		s = s[:logTextMost] + "…"
	}
	return strconv.Quote(s)
}

// logTextMost is how much of a text from outside magpie a log line keeps.
const logTextMost = 500

// pastedCallback takes the address a sign-in's browser was sent back to,
// for a magpie that browser can't reach. Only this sign-in's own address is
// taken: its port and path, and its state. It goes through the handler the
// callback port serves, so it is checked and traded for the account just as
// the browser's own would be, and only once: whichever of the two comes
// first finishes the sign-in, and the other waits for how that went.
func (s *signInFlow) pastedCallback(raw string) error {
	s.mu.Lock()
	st, srv, redirect := s.st, s.srv, s.redirect
	s.mu.Unlock()
	if !st.PasteCallback || srv == nil {
		return errors.New("this sign-in can't be finished from a pasted address")
	}
	if st.State != "waiting" {
		return errors.New("this sign-in is over; start it again")
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" || u.RawQuery == "" {
		return errors.New("paste the whole address the browser ended on, starting with http://")
	}
	if !s.ownCallback(u, redirect) {
		return errors.New("that address isn't from this sign-in: paste the one its browser tab ended on")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+u.Host+u.RequestURI(), nil)
	if err != nil {
		return err
	}
	rep := &pastedReply{h: http.Header{}}
	srv.Handler.ServeHTTP(rep, req)

	s.mu.Lock()
	claimed := s.claimed
	s.mu.Unlock()
	if !claimed {
		if st := s.status(); st.State == "failed" {
			return errors.New(st.Error)
		}
		return errors.New("that address didn't finish the sign-in; start it again")
	}
	select {
	case <-s.done:
	case <-ctx.Done():
		return errors.New("the sign-in is still finishing; magpie shows the account when it's done")
	}
	switch st := s.status(); st.State {
	case "done", "conflict":
		// a conflict (an area's, to an account magpie has) is told by
		// the sign-in's state, as a plugin's pasted address is (T-227)
		return nil
	case "failed":
		return errors.New(st.Error)
	}
	return errors.New("the sign-in was canceled")
}

// ownCallback says whether a pasted address is where this sign-in's page
// sends the browser back to.
func (s *signInFlow) ownCallback(u *url.URL, redirect string) bool {
	want, err := url.Parse(redirect)
	if err != nil || u.Port() != want.Port() {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1":
	default:
		return false
	}
	q := u.Query()
	return u.Path == want.Path && q.Get("state") == s.state
}

// pastedReply is what the callback handler answers a pasted address; only
// its status and where it sends the browser on to count.
type pastedReply struct {
	h    http.Header
	code int
}

func (p *pastedReply) Header() http.Header { return p.h }
func (p *pastedReply) WriteHeader(code int) {
	if p.code == 0 {
		p.code = code
	}
}
func (p *pastedReply) Write(b []byte) (int, error) {
	p.WriteHeader(http.StatusOK)
	return len(b), nil
}

// trading is ctx, at most d, for trading a pasted code or key with a
// plugin: it is given up on as the sign-in ends (finish), so a cancel
// reaches the plugin's host before it saves. One ended already gives a
// ctx done.
func (s *signInFlow) trading(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(ctx, d)
	s.mu.Lock()
	if s.finished {
		cancel()
	} else {
		s.trade = cancel
	}
	s.mu.Unlock()
	return ctx, cancel
}

// claim takes a sign-in's callback for one caller: the browser's own and a
// pasted address can both arrive, and a code is traded only once.
func (s *signInFlow) claim() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.State != "waiting" || s.claimed || s.finished {
		return false
	}
	s.claimed = true
	return true
}

// WaitSignIn blocks until a sign-in is over, for the command line.
func WaitSignIn(ctx context.Context, id string) (SignInState, error) {
	signIns.Lock()
	s, ok := signIns.m[id]
	signIns.Unlock()
	if !ok {
		return SignInState{}, errors.New("no such sign-in")
	}
	select {
	case <-s.done:
		return s.status(), nil
	case <-ctx.Done():
		s.finish(SignInState{State: "canceled"})
		return s.status(), ctx.Err()
	}
}

func (s *signInFlow) status() SignInState {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.st
	st.secrets = s.secrets
	st.ProxyFixed = st.State == "waiting" && s.proxyFixed()
	return st
}

// give records what the user gave the sign-in, never said back.
func (s *signInFlow) give(x SignInSecrets) {
	s.mu.Lock()
	s.secrets = s.secrets.With(x)
	s.mu.Unlock()
}

// finish records the outcome once and lets the callback server go. A
// sign-in done reads as done only once its account is shown again, so the
// window, seeing it done, finds the account listed.
func (s *signInFlow) finish(out SignInState) bool {
	s.mu.Lock()
	if s.finished || s.kept && out.State == "canceled" {
		s.mu.Unlock()
		return false
	}
	s.finished = true
	s.ended.Store(time.Now().UnixNano())
	s.over.Store(true)
	back := false
	if out.State == "done" {
		// signed in to an account listed already, or, started for one, to
		// another, which leaves that one to be signed in again still
		out.Again = slices.Contains(s.listed, accountKey(out.User))
		if s.user != "" && out.User != "" && accountKey(s.user) != accountKey(out.User) {
			out.For = s.user
		}
		back = slices.Contains(s.lapsed, accountKey(out.User))
		// an area's pick is the area's to put on, never the owner's
		// own value (an account another has would be written over)
		agent, proxy, chosen, onDone := s.st.Agent, s.proxy, s.chosen && !s.area, s.onDone
		// Done is told whose sign-in it is, and the proxy it went
		// through: the area claims by agent, and puts on that proxy
		out.ID, out.Agent, out.Proxy = s.st.ID, agent, proxy
		s.mu.Unlock()
		// signing in again brings back an account removed from magpie
		_ = ShowAccount(agent)
		if onDone != nil {
			out = onDone(out)
		}
		if !out.Again {
			noteSignedIn(agent, out.User)
		}
		if chosen {
			// the proxy picked for it is the account's from now on
			if err := keepSignInProxy(agent, out.User, proxy); err != nil {
				out.Error = "signed in, but its proxy wasn't kept: " + err.Error()
			}
		}
		s.mu.Lock()
	}
	out.ID, out.Agent, out.URL, out.Code, out.Proxy = s.st.ID, s.st.Agent, s.st.URL, s.st.Code, s.st.Proxy
	if out.State == "failed" {
		out.ProxyUsed = s.used
	}
	// a sign-in's failure is shown, logged and pasted into reports: a
	// token a vendor's (or a plugin's) error quoted goes out of it here,
	// where every sign-in ends (QuotedReply)
	out.Error = redact.Scrub(out.Error)
	s.st = out
	stop, srv, said, user, ofPlugin, trade := s.stop, s.srv, s.said, s.user, s.ofPlugin, s.trade
	if out.State == "failed" && s.used != nil {
		// the proxy the CLI was given, beside how it ended (T-103)
		if said != "" {
			said += "; "
		}
		said += s.used.logText()
	}
	s.mu.Unlock()
	// the window says how it ended only while it is open: the log keeps it,
	// after the lock, as its writer can block
	switch out.State {
	case "failed":
		at := SignInState{ID: out.ID, Agent: out.Agent, User: user}
		if said != "" {
			line := signInLine(at, "failed", out.status)
			if out.Error != "" {
				line += ": " + logReason(out.Error)
			}
			log.Print(line + " (" + said + ")")
			break
		}
		logSignIn(at, "failed", out.status, out.Error)
	case "done":
		line := signInLine(SignInState{ID: out.ID, Agent: out.Agent, User: out.User}, "done", 0)
		if out.Error != "" {
			line += ": " + logReason(out.Error)
		}
		if out.For != "" {
			line += " (another account than " + logName(out.For) + ", the one it was started for, which still has to be signed in again)"
		}
		log.Print(line)
		// one that had to be signed in again isn't any more; a plugin's
		// account says so as its lapse is cleared
		if back && !ofPlugin {
			logUnlapsed(out.Agent, out.User, "signed in again in magpie")
		}
	case "canceled":
		logSignIn(SignInState{ID: out.ID, Agent: out.Agent, User: user}, "canceled", 0, "")
	}
	unreserveSignIn(s)
	close(s.done)
	if stop != nil {
		stop()
	}
	if trade != nil {
		trade()
	}
	if srv == nil {
		return true
	}
	go func() {
		// after the browser has had its page
		time.Sleep(time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()
	return true
}

func (s *signInFlow) callback(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/callback", "/auth/callback", "/oauth2callback", "/oauth-callback":
	case "/cancel":
		s.finish(SignInState{State: "canceled"})
		w.WriteHeader(http.StatusNoContent)
		return
	default:
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	if s.status().State != "waiting" {
		signInPage(w, false, "This sign-in is over", "Start it again from magpie.")
		return
	}
	if e := q.Get("error"); e != "" {
		msg := q.Get("error_description")
		if msg == "" {
			msg = e
		}
		s.finish(SignInState{State: "failed", Error: msg})
		signInPage(w, false, "Sign-in didn't finish", msg)
		return
	}
	if q.Get("state") != s.state || q.Get("code") == "" {
		// not ours: someone else's page, or a stale tab
		signInPage(w, false, "This link isn't from magpie's sign-in", "Start it again from magpie.")
		return
	}
	if !s.claim() {
		// its address was pasted too, and that one is being finished
		signInPage(w, false, "This sign-in is already finishing", "magpie shows the account when it's done.")
		return
	}
	ctx, cancel := context.WithTimeout(s.via(r.Context()), 30*time.Second)
	defer cancel()
	if app, ok := googleAppOf(s.st.Agent); ok {
		s.googleDone(ctx, w, app, q.Get("code"))
		return
	}
	if s.st.Agent == ChatGPTAPIID {
		s.siwcDone(ctx, w, q)
		return
	}
	l, err := s.exchange(ctx, q.Get("code"))
	if err == nil {
		var using bool
		if err = keepLogin(ctx, func() (err error) { using, l.User, err = addLoginOf(l, areaSignIn(ctx)); return err }); err == nil {
			s.finish(SignInState{State: "done", User: l.User, Plan: l.Plan, Using: using})
			signInPage(w, true, "You're signed in", fmt.Sprintf("%s is added to magpie. You can close this tab.", l.User))
			return
		}
	}
	s.finish(failedWith(err))
	signInPage(w, false, "Sign-in didn't finish", err.Error())
}

// googleDone finishes a Gemini CLI or Antigravity sign-in: the account is
// kept beside the others, in use at once.
func (s *signInFlow) googleDone(ctx context.Context, w http.ResponseWriter, app googleApp, code string) {
	g, plan, err := googleExchange(ctx, app, code, s.verifier, s.redirect)
	if err == nil {
		err = keepLogin(ctx, func() error { return addGoogleLogin(app.agent, g.user, plan, g.auth) })
	}
	if err != nil {
		s.finish(failedWith(err))
		signInPage(w, false, "Sign-in didn't finish", err.Error())
		return
	}
	using := false
	if own, ok := geminiOwnLogin(); ok && app.agent == "gemini" && strings.EqualFold(own.user, g.user) {
		using = true
	}
	s.finish(SignInState{State: "done", User: g.user, Plan: plan, Using: using})
	signInPage(w, true, "You're signed in", fmt.Sprintf("%s is added to magpie. You can close this tab.", g.user))
}

// exchange trades the code for tokens and makes them into a login.
func (s *signInFlow) exchange(ctx context.Context, code string) (savedLogin, error) {
	return codexExchange(ctx, code, s.verifier, s.redirect)
}

func postToken(ctx context.Context, tokenURL, ctype string, body []byte, out any) error {
	return postTokenAs(ctx, tokenURL, ctype, "", body, out)
}

// postTokenAs is postToken asked with bearer, a token already had, when it
// isn't "" (Google's IAM Credentials, which trades one for another).
func postTokenAs(ctx context.Context, tokenURL, ctype, bearer string, body []byte, out any) error {
	return postTokenWith(ctx, tokenURL, ctype, bearer, nil, body, out)
}

// postTokenWith is postTokenAs sent with the headers in h too (Codex's
// own, codexClientHeaders).
func postTokenWith(ctx context.Context, tokenURL, ctype, bearer string, h http.Header, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range h {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("Accept", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := Keyed(http.DefaultClient).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error            any    `json:"error"`
			ErrorDescription string `json:"error_description"`
			Detail           string `json:"detail"`
			Message          string `json:"message"` // Connect RPC errors
		}
		_ = json.Unmarshal(b, &e)
		msg := e.ErrorDescription
		if msg == "" {
			msg = e.Detail
		}
		if msg == "" {
			msg = e.Message
		}
		if msg == "" {
			if m, ok := e.Error.(map[string]any); ok {
				msg, _ = m["message"].(string)
			} else if s, ok := e.Error.(string); ok {
				msg = s
			}
		}
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return &tokenRefused{resp.StatusCode, msg}
	}
	return json.Unmarshal(b, out)
}

// tokenRefused is a token endpoint's refusal, as postToken answers it.
type tokenRefused struct {
	status int
	msg    string
}

func (e *tokenRefused) Error() string {
	return fmt.Sprintf("the sign-in was refused (%d): %s", e.status, e.msg)
}

// claudeLogin is a Claude sign-in as magpie keeps it.
func claudeLogin(c claudeCredentials, acct map[string]any) (savedLogin, error) {
	email, _ := acct["emailAddress"].(string)
	if email == "" {
		return savedLogin{}, errors.New("Claude didn't say which account signed in")
	}
	auth, err := c.marshal()
	if err != nil {
		return savedLogin{}, err
	}
	profile, _ := json.Marshal(acct)
	return savedLogin{Agent: "claude", User: claudeUser(email, c.OAuth.SubscriptionType, acct), Plan: claudeLivePlan(c, "", acct), Auth: auth, Profile: profile}, nil
}

func codexExchange(ctx context.Context, code, verifier, redirect string) (savedLogin, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect},
		"client_id": {codexClientID}, "code_verifier": {verifier}}
	var tok struct {
		IDToken      string `json:"id_token"`
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	// sent as Codex sends it (codex-rs OAuthClient::exchange_code)
	h := http.Header{}
	codexClientHeaders(h, codexVersion())
	if err := postTokenWith(ctx, codexTokenURL, "application/x-www-form-urlencoded", "", h, []byte(form.Encode()), &tok); err != nil {
		return savedLogin{}, err
	}
	if tok.AccessToken == "" || tok.RefreshToken == "" || tok.IDToken == "" {
		return savedLogin{}, errors.New("ChatGPT sent back no token")
	}
	return codexLogin(tok.IDToken, tok.AccessToken, tok.RefreshToken, "")
}

// codexLogin is a ChatGPT sign-in as magpie keeps it: auth.json as `codex
// login` writes it. accountID is used when the ID token doesn't name one.
func codexLogin(idToken, accessToken, refreshToken, accountID string) (savedLogin, error) {
	id := jwtClaims(idToken)
	user := codexUser(id)
	if user == "" {
		return savedLogin{}, errors.New("ChatGPT didn't say which account signed in")
	}
	if a := claimString(id, "https://api.openai.com/auth", "chatgpt_account_id"); a != "" {
		accountID = a
	}
	auth, err := json.MarshalIndent(map[string]any{
		"OPENAI_API_KEY": nil,
		"auth_mode":      "chatgpt",
		"tokens": map[string]string{"id_token": idToken, "access_token": accessToken,
			"refresh_token": refreshToken, "account_id": accountID},
		"last_refresh": time.Now().UTC().Format(time.RFC3339Nano),
	}, "", "  ")
	if err != nil {
		return savedLogin{}, err
	}
	return savedLogin{Agent: "codex", User: user, Plan: claimString(id, "https://api.openai.com/auth", "chatgpt_plan_type"), Auth: auth}, nil
}

// addLogin keeps a freshly signed-in account. The agent is signed in to it
// too when it has no account yet, or had this one: the new tokens replace
// the old, so one refresh token stays in one place. Its kept usage
// reading goes (StaleAllowance): it was read under the old sign-in, and
// for a minute it would answer for the new one, a refusal and all.
func addLogin(l savedLogin) (using bool, err error) {
	using, _, err = addLoginOf(l, false)
	return using, err
}

// addLoginOf is addLogin, for an area's sign-in (magpieOnly) the account
// magpie's alone: the agent is signed in to it only when it was already.
// saved is the name it is kept by (codexName: a second Team seat of one
// email is told apart by its workspace, "email · workspace"), which the
// sign-in says it ended with, so it is that account an area claims and
// Again is judged of, and what a sign-in does next by the account's name
// (the proxy picked for it, @zzstar101 on X) is done to it, not to the
// first workspace.
func addLoginOf(l savedLogin, magpieOnly bool) (using bool, saved string, err error) {
	return addLoginWith(l, magpieOnly, nil, nil)
}

// addLoginOfCtr is addLoginOf for a Claude sign-in in a container, with
// the time zone and language it named (ctrEnv): kept with the account's
// accounts.<email> entry, so its container has the same as the sign-in's.
func addLoginOfCtr(l savedLogin, magpieOnly bool, ctrEnv map[string]string) (using bool, saved string, err error) {
	return addLoginWith(l, magpieOnly, nil, ctrEnv)
}

// addLoginWith is addLoginOf that, with claim set, keeps a new account
// alone (an area's import, T-220): one magpie has, signed in here or
// saved, is ErrKnownAccount with nothing written, and claim is asked to
// take the new one by the name it is kept by before anything is.
func addLoginWith(l savedLogin, magpieOnly bool, claim func(user string) error, ctrEnv map[string]string) (using bool, saved string, err error) {
	defer func() { // under the name it is kept by (codexName), once loginsMu is let go
		if err == nil {
			StaleAllowance(l.Agent, l.User)
		}
	}()
	defer func() { // once loginsMu is let go: where a Claude account just added runs
		// an area's import (claim set) says nothing of whose account it is:
		// its log names no email (admin_import_test)
		if err == nil && l.Agent == "claude" && saved != "" && claim == nil {
			logClaudeSignIn(saved)
		}
	}()
	defer claudeCtrsRemove() // once loginsMu is let go
	loginsMu.Lock()
	defer loginsMu.Unlock()
	if l.Agent == "claude" {
		// the sign-in Claude Code has is read, kept and maybe written
		// over below: not while it refreshes it (#4532)
		release, err := claudeRefreshLocks()
		if err != nil {
			return false, "", err
		}
		defer release()
		forgetClaudeCredential()
	}
	l.Seen = time.Now().UTC().Truncate(time.Second)
	live, signedIn := liveLogin(l.Agent)
	ls := readLogins()
	l.User = codexName(ls, l)
	if claim != nil {
		if signedIn && sameLogin(live, l) || slices.ContainsFunc(ls, func(x savedLogin) bool { return sameLogin(x, l) }) {
			return false, "", ErrKnownAccount
		}
		if err := claim(l.User); err != nil {
			return false, "", err
		}
	}
	using = !signedIn || sameLogin(live, l)
	if magpieOnly {
		using = signedIn && sameLogin(live, l)
	}
	if l.Agent == "claude" && !signedIn && claudeCtrRuns() { // flyingfish: claudectr
		// the containers are on: the account is magpie's own, run in its
		// container, never made Claude Code's own sign-in in ~/.claude,
		// which runs on this machine and in none (claudeCtrTake)
		using = false
	}
	if l.Agent == "claude" && claudeSetupToken(l.Auth) != "" {
		// Claude Code itself can't be signed in to a setup-token: the
		// account is magpie's alone, its own sign-in left as it is
		using = false
	}
	if l.AccessOnly {
		// kept access token only: Codex would renew it, so it is magpie's
		// alone, and never the one Codex holds here or in another folder
		if signedIn && (sameLogin(live, l) || sameRefresh(live.Auth, l.Auth)) || codexHeldFolder(ls, l) != "" {
			return false, "", errAccessOnlyHeld
		}
		using = false
	}
	if first := claudeStandIn(ls); !signedIn && l.Agent == "claude" && first != "" {
		// logged out of Claude Code with accounts in magpie: it stays so,
		// as the user left it (a claude.ai sign-in beside magpie's token
		// has Claude Code warn), and the account is magpie's alone. The
		// one served first till now, seen last, stays on behind it.
		using = false
		for i := range ls {
			if ls[i].Agent == "claude" && strings.EqualFold(ls[i].User, first) && !ls[i].Paused && !sameLogin(ls[i], l) {
				ls[i].On = true
			}
		}
	}
	if signedIn && !using {
		// the current account, as fresh as the agent has it
		live.Seen = l.Seen
		ls = upsertLogin(ls, live)
	}
	// signed in again to an account Codex keeps in another of its folders
	// (CODEX_HOME=…, charliepu on Discord): the new tokens go there, where
	// Codex and magpie both read it, or the next look would read the old
	// ones back over them
	held := ""
	if l.Agent == "codex" && !using && !l.AccessOnly {
		held = codexHeldFolder(ls, l)
		l.Home = held
	}
	// a second account is in use beside the first straight away, as a
	// second key is: it takes over when the first runs out
	l.On = !using
	// the credential is stored first: a keychain write that fails (the
	// login keychain out of reach over ssh, #4563) leaves logins.json as
	// it was, the account not kept, so signing in again or importing the
	// same file another time isn't told it is already there
	if held != "" {
		if err := saveCodexLogin(held, l.Auth); err != nil {
			return false, "", err
		}
		forgetCodexSignInGone(held)
	}
	if using {
		switch l.Agent {
		case "codex":
			// where Codex's config.toml keeps it (#2367)
			err = saveCodexLogin(codexHome(), l.Auth)
		case "claude":
			err = putClaudeLogin(l)
		}
		if err != nil {
			return false, "", err
		}
	}
	next := upsertLogin(ls, l)
	took := false
	// an area's import (claim set) never touches the owner's
	// claude-containers.json: the account is the area's, and its name is
	// never in an error handed back (T-388 review)
	if l.Agent == "claude" && claim == nil && !using && slices.ContainsFunc(next, func(x savedLogin) bool { return sameLogin(x, l) }) {
		// magpie's own, not Claude Code's: its container is on, and this
		// is before the account is saved, so a file that can't be
		// written leaves no account to run on this machine instead
		var err error
		if took, err = claudeCtrTake(l.User, ctrEnv); err != nil { // flyingfish: claudectr
			return false, "", err
		}
	}
	if err := writeLogins(next); err != nil {
		if took {
			// the entry alone would keep Claude Code off an account
			// magpie doesn't have
			claudeCtrDrop(l.User)
		}
		return false, "", err
	}
	if l.Agent == "claude" {
		// signed in afresh: what Claude Code kept for it beside the
		// agent's own is an older sign-in, and gives way
		forgetClaudeDir(l.User)
	}
	loginsSeenAt.Store(0)
	forgetAccountCaches()
	return using, l.User, nil
}

// codexHeldFolder is the other Codex folder that holds l's account now,
// as saved in ls (Home, codexHomeLogins): "" when none does.
func codexHeldFolder(ls []savedLogin, l savedLogin) string {
	for _, x := range ls {
		if x.Agent != "codex" || x.Home == "" || !sameLogin(x, l) {
			continue
		}
		if in, ok := codexLoginIn(x.Home); ok && sameLogin(in, l) {
			return x.Home
		}
	}
	return ""
}

// signInPage is what the browser shows at the end: magpie's, in its own
// quiet black and white, never the vendor's "return to the CLI".
// magpieLogo is magpie's mark (build/icon/magpie-small.svg), signing the
// page the browser lands on after a sign-in.
//
//go:embed magpie.svg
var magpieLogo string

func signInPage(w http.ResponseWriter, ok bool, title, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
	}
	mark := `<path d="M5 12.5l4.5 4.5L19 7.5"/>`
	if !ok {
		mark = `<path d="M7 7l10 10M17 7L7 17"/>`
	}
	fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark">
<title>magpie · %[1]s</title><style>
:root{--bg:#fafafa;--fg:#111;--muted:#6b6b6b;--line:#e4e4e4;--card:#fff;color-scheme:light dark}
@media (prefers-color-scheme:dark){:root{--bg:#0e0e0e;--fg:#f2f2f2;--muted:#9a9a9a;--line:#262626;--card:#161616}}
*{box-sizing:border-box}html,body{height:100%%;margin:0}
body{background:var(--bg);color:var(--fg);font:15px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;display:grid;place-items:center;padding:16px}
.card{width:100%%;max-width:380px;background:var(--card);border:1px solid var(--line);border-radius:16px;padding:32px 28px;text-align:center;animation:in .4s cubic-bezier(.2,.8,.2,1)}
.mark{width:44px;height:44px;margin:0 auto 18px;border-radius:50%%;display:grid;place-items:center;background:var(--fg);color:var(--bg)}
.mark svg{width:22px;height:22px;fill:none;stroke:currentColor;stroke-width:2.2;stroke-linecap:round;stroke-linejoin:round}
h1{font-size:18px;font-weight:620;margin:0 0 6px;letter-spacing:-.01em}p{margin:0;color:var(--muted);font-size:14px;overflow-wrap:anywhere}
.by{margin-top:24px;display:flex;align-items:center;justify-content:center;gap:7px;font-size:12.5px;font-weight:560;color:var(--muted);letter-spacing:.01em}
.by svg{width:20px;height:20px;fill:currentColor}
@keyframes in{from{opacity:0;transform:translateY(6px) scale(.98)}}
</style></head><body><div class="card"><div class="mark"><svg viewBox="0 0 24 24">%[3]s</svg></div>
<h1>%[1]s</h1><p>%[2]s</p><div class="by">%[4]smagpie</div></div></body></html>`, html.EscapeString(title), html.EscapeString(msg), mark, magpieLogo)
}
