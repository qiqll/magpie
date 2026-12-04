package gateway

// A decision group (provider/decide_group.go) is asked at /v1/systemone as
// a chat group is asked a conversation (ARNO on Discord: 给decision模型也加
// 上group功能): "group/<id>", or the group's id or name, goes to its models'
// keys and accounts in the group's routing order, and one that fails as a
// chat request would fail over (retryable) rests, the next asked, each try
// in the routing log.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

// decisionGroupOf is the decision group a System One request's model names:
// "group/<id>", or a group's id or name as GroupFor takes it. ok is false
// when it names none, and the model goes to RouteDecider; err is said to
// the caller when it names a group System One can't ask (a chat group, or
// one switched off or gone), with its status.
func decisionGroupOf(asked string) (g provider.Group, ms []provider.Member, ok bool, status int, err error) {
	ref := strings.TrimSpace(asked)
	explicit := provider.IsGroupRef(ref)
	if !explicit {
		gid, found := provider.GroupFor(ref)
		if !found {
			return g, nil, false, 0, nil
		}
		ref = gid
	}
	g, ms, found := provider.FindGroup(ref)
	if !found {
		if !explicit {
			return g, nil, false, 0, nil
		}
		if off, isOff := provider.DisabledGroup(ref); isOff {
			return g, nil, false, http.StatusNotFound, fmt.Errorf("the routing group %s is switched off in Magpie, so %q is not served; switch it on again on Magpie's Routing page to use it", off.Name, asked)
		}
		return g, nil, false, http.StatusNotFound, fmt.Errorf("magpie has no routing group %q", strings.TrimPrefix(ref, provider.GroupPrefix))
	}
	if !g.Decides() {
		if !explicit {
			return provider.Group{}, nil, false, 0, nil // a chat group by that name: a model of it may still be one
		}
		return g, nil, false, http.StatusBadRequest, fmt.Errorf("the routing group %s holds models that hold conversations; System One asks a group of decision models, or a decision model as \"provider/model\"", g.Name)
	}
	return g, ms, true, 0, nil
}

// decideTries are the keys and accounts of a decision group's models, in
// the group's routing order — those resting after the rest, as for a
// chat — with the models of it that answer no System One left out. left
// and order are what the routing log shows of the plan.
func (s *Server) decideTries(g provider.Group, ms []provider.Member) ([]candidate, planned, []provider.Member) {
	ms = slices.DeleteFunc(slices.Clone(ms), func(m provider.Member) bool { return !m.Provider.DecidesModel(m.Model) })
	if len(ms) == 0 {
		return nil, planned{}, nil
	}
	cs, pl := s.planGroup(g, ms, provider.Chat)
	return cs, pl, ms
}

// decideFailed rests a candidate whose System One call failed as status,
// header and body say, the way a chat's failed try rests: not when the
// request itself was at fault (its shape, its prompt, its content), which
// would fail the same at any. It returns why it failed, and its rest when
// it rests.
func (s *Server) decideFailed(c candidate, status int, header http.Header, body []byte) (string, *Rest) {
	if shapeRefused(status, body) || promptRefused(status, body) || protectionRefused(status, body) || zdrRefused(status, body) || !retryable(status, body) {
		return failureOf(c, status, body), nil
	}
	rest := s.restAfter(c, status, header, body)
	return rest.Why, &rest
}

// serveDecisionGroup answers a System One request to the decision group g
// (decisionGroupOf), its models ms: each of the group's keys and accounts
// in turn until one answers, or the last one's answer passed on.
func (s *Server) serveDecisionGroup(w http.ResponseWriter, r *http.Request, body []byte, asked string, g provider.Group, ms []provider.Member) {
	start := time.Now()
	if refuseOff(w, provider.Chat, asked) { // every model of it disabled (#1867)
		return
	}
	// routed as the calling key says, where it says (justforlxz on X)
	g = keyRouted(access.Caller(r.Context()), g.Live())
	r = heldByGroup(r, g) // held to the group's accounts, if it is
	keyWho, keyHeld := keyHolds(r)
	accWho, accHeld := accountHolds(r)
	// a gateway key held to some models (#882) names the group, or the
	// models of it it may use
	if !groupGiven(r, keyWho, keyHeld, g, ms) {
		msg := keyModelError(keyWho, asked)
		if groupBarred(keyWho, g) { // bound to other keys
			msg = groupKeysError(keyWho, g)
		}
		writeError(w, provider.Chat, http.StatusForbidden, msg)
		return
	}
	// a model a pause rule holds for now is out, as for a chat
	ms, paused := provider.PausedOut(g, ms, agentOf(r), "", ruleClock())
	if len(ms) == 0 && len(paused) > 0 {
		writeError(w, provider.Chat, http.StatusServiceUnavailable, pausedError(asked, paused))
		return
	}
	// a request with audio asks only the members that read it (#7790)
	if audio, msg := systemOneAudio(body); msg != "" {
		writeError(w, provider.Chat, http.StatusBadRequest, msg)
		return
	} else if audio {
		ms = slices.DeleteFunc(slices.Clone(ms), func(m provider.Member) bool { return !(systemOneTarget{m.Provider, m.Model}).takesAudio() })
		if len(ms) == 0 {
			writeError(w, provider.Chat, http.StatusBadRequest, fmt.Sprintf("no decision model of the group %s can take audio: magpie's System One carries \"audio\" only to Google's gemini-decision-1 (and to another magpie). Add one to the group, or send the request without audio", g.Name))
			return
		}
	}
	cs, pl, ms := s.decideTries(g, ms)
	if len(ms) == 0 {
		writeError(w, provider.Chat, http.StatusNotFound, fmt.Sprintf("no decision model of the group %s can be asked now: their providers are switched off or gone", g.Name))
		return
	}
	if keyHeld || accHeld {
		who := keyWho
		if !keyHeld {
			who = accWho
		}
		var members map[string]bool
		if keyHeld {
			members = groupKeeps(keyWho, g, ms)
		}
		var held bool
		if cs, pl, held = allowedCandidates(who, cs, pl, members); len(cs) == 0 && held {
			writeError(w, provider.Chat, http.StatusForbidden, keyAccountsError(who, asked))
			return
		}
		// every member left is one a spent limit of the key's counts
		if len(cs) == 0 && keyHeld && len(members) == 0 {
			if st, msg := keyGroupRefusal(w, keyWho, asked, ms); st == http.StatusTooManyRequests {
				writeError(w, provider.Chat, st, msg)
				return
			}
		}
	}
	// a user's, bound by user: each member's provider on its user's own
	// alone, narrowed as the tries reach it (groupUsers), never another
	// user's; the first here, after the key's holds as a turn's
	gu := s.groupUsersOf(r, ms, cs, pl)
	if gu != nil {
		if cs, pl = gu.begin(cs, pl); len(cs) == 0 && gu.refused != nil {
			s.answerUserRefused(w, r, provider.Chat, &Call{Model: asked}, gu.refused)
			return
		}
	} else {
		cs = probeOne(cs) // of those resting, only the one back soonest (#1799)
	}
	if len(cs) == 0 {
		writeError(w, provider.Chat, http.StatusServiceUnavailable, fmt.Sprintf("no key or account of the group %s's decision models may serve them now", g.Name))
		return
	}
	s.serveDecideUsers(w, r, body, asked, start, cs, pl, groupRef(g, ms), gu.tries(), gu)
}

// userTries are a request's userTry of each provider usersOn bound it on,
// by the provider's id: a decision group's members may be of several.
type userTries map[string]*userTry

// groupUsers narrows a decision group's keys and accounts for r, bound by
// user, to r's user's own of each member's provider (usersOn), as a
// decision provider asked alone is (serveSystemOne, askDecider): never
// another user's. A provider is narrowed only as the tries reach it (at),
// so the user is bound on those the request goes to, not on each member's
// provider a group lists: a fallback's seats aren't taken while the first
// answers.
type groupUsers struct {
	s       *Server
	r       *http.Request
	members map[string]provider.Provider
	pools   map[string]pooled // each provider's keys and accounts, before
	done    map[string]bool   // providers narrowed
	us      userTries
	refused error // the first provider's refusal of the user (a userRefusedError)
}

// pooled is a provider's candidates of a group's, planned index for index.
type pooled struct {
	cs []candidate
	pl planned
}

// groupUsersOf is the groupUsers of r's decision group of members ms, its
// candidates cs planned as pl; nil bound by session.
func (s *Server) groupUsersOf(r *http.Request, ms []provider.Member, cs []candidate, pl planned) *groupUsers {
	if !s.bind.byUser() {
		return nil
	}
	g := &groupUsers{s: s, r: r, members: map[string]provider.Provider{}, pools: map[string]pooled{}, done: map[string]bool{}, us: userTries{}}
	for _, m := range ms {
		g.members[m.Provider.ID] = m.Provider
	}
	for _, c := range cs {
		if _, ok := g.pools[c.p.ID]; !ok {
			pid := c.p.ID
			of, ofPl := keepIn(cs, pl, func(c candidate) bool { return c.p.ID == pid })
			g.pools[pid] = pooled{of, ofPl}
		}
	}
	return g
}

// tries is g's userTries, nil for none.
func (g *groupUsers) tries() userTries {
	if g == nil {
		return nil
	}
	return g.us
}

// bound says pid is a provider whose keys or accounts usersOn narrows.
func (g *groupUsers) bound(pid string) bool {
	p, ok := g.members[pid]
	return !ok || p.Account != nil || p.Key != ""
}

// begin narrows cs to the user's own of the first provider (at), and pl,
// what the routing log shows, to the keys and accounts of those with none
// to narrow and that one's own: no provider's others, which may be other
// users', until the tries reach it.
func (g *groupUsers) begin(cs []candidate, pl planned) ([]candidate, planned) {
	keep := func(w Weighed) bool { return !g.bound(w.Provider) }
	out := planned{order: slices.Clone(pl.order), left: slices.Clone(pl.left)}
	out.order = slices.DeleteFunc(out.order, func(w Weighed) bool { return !keep(w) })
	out.left = slices.DeleteFunc(out.left, func(w Weighed) bool { return !keep(w) })
	if len(cs) == 0 {
		return cs, out
	}
	cs = g.at(cs, 0, func(order, left []Weighed) {
		out.order, out.left = append(out.order, order...), append(out.left, left...)
	})
	return cs, out
}

// at narrows cs, from i on, to the user's own of the provider of cs[i]
// when the tries reach it first, and again for the next while that one
// has none of the user's: its own take its places in the group's order,
// its first first (more of them than places after its last), and a
// provider whose binding refuses the user is left out, the first such
// refusal kept. seen is told the routing log's plan of each narrowed.
func (g *groupUsers) at(cs []candidate, i int, seen func(order, left []Weighed)) []candidate {
	if g == nil {
		return cs
	}
	for i < len(cs) && !g.done[cs[i].p.ID] {
		pid := cs[i].p.ID
		g.done[pid] = true
		p, member := g.members[pid]
		var own []candidate
		switch {
		case !member:
			// not a member's provider: none of the user's known, never asked
		case !g.bound(pid):
			continue // nothing to narrow: its own are cs's
		default:
			pool := g.pools[pid]
			mine, opl, u, err := g.s.usersOn(g.r, p, pool.cs, pool.pl)
			if err != nil {
				if g.refused == nil {
					g.refused = err
				}
				break
			}
			if u == nil {
				continue // nothing bound: as planned
			}
			own, g.us[pid] = probeOne(mine), u // of those resting, only the one back soonest (#1799)
			if seen != nil {
				seen(opl.order, opl.left)
			}
		}
		out := slices.Clone(cs[:i])
		k, after := 0, -1
		for _, c := range cs[i:] {
			if c.p.ID != pid {
				out = append(out, c)
				continue
			}
			if k < len(own) {
				out, after, k = append(out, own[k]), len(out), k+1
			}
		}
		if k < len(own) {
			if after < 0 {
				after = i - 1
			}
			out = slices.Insert(out, after+1, own[k:]...)
		}
		cs = out
	}
	return cs
}

// decideKeys are a decision provider's keys or accounts that may be asked
// model, in its own routing's order (Smart, In order, In turn…), those
// resting after a failure behind the rest — planned as a chat's are, its
// fallbacks left out: a provider of several keys asked by itself, as a
// group's classifier or at /v1/systemone, fails over among them as a
// decision group's members do (fflake33 on Discord: a TypeSafe Jev key
// out of quota was asked on every turn, the next never).
func (s *Server) decideKeys(p provider.Provider, model string) ([]candidate, planned) {
	p.Fallback = nil
	cs, pl := s.plan(p, model, provider.Chat)
	// an OpenAI key's gpt-6-luna is asked at OpenAI's Decisions API
	// (askClassifierIn): each of its keys there
	for i := range cs {
		if d, ok := cs[i].p.OpenAIDecider(cs[i].model); ok {
			cs[i].p = d
		}
	}
	// a key on another of its preset's plans is asked at that plan's
	// endpoints, where there may be no System One (Volcengine's Coding
	// Plan beside its pay as you go): never there
	cs = slices.DeleteFunc(cs, func(c candidate) bool { return !c.p.Decides() })
	return cs, pl
}

// serveDecideTries answers a System One request with cs, a decision
// group's keys and accounts or one decision provider's, each in turn until
// one answers, the last one's answer passed on: one that fails as a chat's
// try would rests, and every try is a Try of one route (group is the
// group it was asked by, nil for a provider). A user's own (u, usersOn;
// nil for none) that fails as a sign-in to make again is passed over for
// the next of its own, else a spare, else the lapse's 429, never the
// vendor's words, as a turn's (userTry.lapsed); any other account that
// has to be signed in again, for the next, else that 429 (lapsedAs).
func (s *Server) serveDecideTries(w http.ResponseWriter, r *http.Request, body []byte, asked string, start time.Time, cs []candidate, pl planned, group *GroupRef, u *userTry) {
	var us userTries
	if u != nil && len(cs) > 0 {
		us = userTries{cs[0].p.ID: u} // one provider's, each of cs
	}
	s.serveDecideUsers(w, r, body, asked, start, cs, pl, group, us, nil)
}

// serveDecideUsers is serveDecideTries with the userTry of each provider
// of cs bound (us): a decision group's, of several, each narrowed to its
// user's own as a failed try hands the request on to it (gu, nil for
// none to narrow).
func (s *Server) serveDecideUsers(w http.ResponseWriter, r *http.Request, body []byte, asked string, start time.Time, cs []candidate, pl planned, group *GroupRef, us userTries, gu *groupUsers) {
	who := callerOf(r)
	// the call is in Recent calls, and with the request archive on is kept
	// there, as a chat's is (wangb on Discord: 请求存档开启, 但是 systemone
	// 的请求没有记录下来): the route names it from the start, as the
	// Routing page reads it once Recent calls has let it go
	capture := &captureResponseWriter{ResponseWriter: w}
	w = capture
	call := Call{Time: start, From: provider.Chat, To: provider.Chat, Model: asked, Provider: cs[0].p.ID, Agent: who.agent, Via: who.via,
		wire: archiving(r, capture, start, body), headers: headerLogOf(r.Context())}
	call.RequestBody, call.RequestTruncated = captureRequestBody(body)
	defer discardArchive(capture)
	tr := s.trace.beginFor(r, Route{Time: start, Agent: who.agent, Session: sessionOf(r.Header), Model: asked, Provider: cs[0].p.ID,
		Group: group, Order: pl.order, Left: pl.left, Archive: call.archiveName()})
	call.Route = tr.ID
	defer func() {
		call.ResponseBody, call.ResponseTruncated = capture.body.text(), capture.body.truncated
		call.Millis = time.Since(start).Milliseconds()
		s.record(call)
	}()
	// the plan of a provider narrowed later, in the routing log too
	seen := func(order, left []Weighed) {
		s.trace.update(tr, func(t *Route) { t.Order, t.Left = append(t.Order, order...), append(t.Left, left...) })
	}
	// masked as the settings say, as a chat's or an embedding's request
	// is, unless every try goes where the user set requests to go
	// unmasked (provider.SkipsRedaction): a state or a question the agent
	// wrote is the user's text like any other, and /v1/decisions,
	// translated here (decisions_systemone.go), was masked on its own
	// route. A masker that fails or is wanted and missing sends nothing.
	went := asked // the model the last try asked for
	if slices.ContainsFunc(cs, func(c candidate) bool { return !c.unmasked() }) {
		mw, masked, done, hits, err := redactedHits(r.Context(), w, body)
		defer done()
		if err != nil { // fails closed
			st := maskStatus(err)
			s.trace.update(tr, func(t *Route) {
				t.Done, t.Status, t.Error, t.Millis = true, st, err.Error(), time.Since(start).Milliseconds()
			})
			call.Status, call.Error = st, err.Error()
			writeError(w, provider.Chat, st, err.Error())
			return
		}
		w, body = mw, masked
		call.RequestBody, call.RequestTruncated = captureRequestBody(body)
		// the record names the try that had it last, not the first
		// planned (noteMaskedUntil)
		m, noted := noteMaskedUntil(r, "systemone", hits, string(body), tr.ID, cs[0].p.ID, asked)
		if m != nil {
			s.trace.update(tr, func(t *Route) { t.Masked = m })
		}
		defer func() { noted(call.Provider, went) }()
	}
	var skipped []string
	for i := 0; i < len(cs); i++ {
		c, last := cs[i], i == len(cs)-1
		// failed, the next provider's own are narrowed before it is said
		// whether this was the last
		handOn := func() {
			cs = gu.at(cs, i+1, seen)
			last = i == len(cs)-1
		}
		at := time.Now()
		went = c.model
		s.trace.update(tr, func(t *Route) {
			t.Provider = c.p.ID
			t.Tries = append(t.Tries, Try{ID: c.rest, Model: c.model, Start: at})
		})
		// each try ends as it went, and the route with the last
		tried := func(status int, msg, fail string, rest *Rest, used Usage) {
			ms := time.Since(at).Milliseconds()
			s.trace.update(tr, func(t *Route) {
				try := &t.Tries[len(t.Tries)-1]
				try.Done, try.Status, try.Millis, try.Error, try.Fail, try.Rest = true, status, ms, msg, fail, rest
				if status < 400 || last || r.Context().Err() != nil {
					t.Done, t.Status, t.Error, t.Millis, t.Tokens = true, status, msg, time.Since(start).Milliseconds(), used.Input+used.Output
					t.Usage = routeUsage(c.p.ID, c.model, used)
				}
			})
		}
		d, err := s.postDecideSent(r.Context(), c.p, c.model, withModel(body, c.model))
		status, b, header := d.status, d.answer, d.header
		call.Provider = c.p.ID
		if err != nil || status >= 400 {
			handOn()
		}
		if err != nil {
			fail, rest := failOther, (*Rest)(nil)
			var tooMany *errRPM
			if r.Context().Err() == nil && !errors.As(err, &tooMany) {
				// unreachable: it rests, as a chat's would
				fail, rest = s.decideFailed(c, http.StatusBadGateway, nil, []byte(err.Error()))
			}
			if !last && r.Context().Err() == nil {
				tried(http.StatusBadGateway, err.Error(), fail, rest, Usage{})
				skipped = append(skipped, c.label()+": "+err.Error())
				continue
			}
			last = true
			tried(http.StatusBadGateway, err.Error(), fail, rest, Usage{})
			msg := err.Error()
			if len(skipped) > 0 {
				msg += " (tried first: " + strings.Join(skipped, "; ") + ")"
			}
			call.Status, call.Error = http.StatusBadGateway, msg
			writeError(w, provider.Chat, http.StatusBadGateway, msg)
			return
		}
		var use struct {
			Model string `json:"model"` // the one that answered, when the reply says
			Usage struct {
				Input  int `json:"input_tokens"`
				Output int `json:"output_tokens"`
			} `json:"usage"`
		}
		_ = json.Unmarshal(b, &use)
		used := Usage{Input: use.Usage.Input, Output: use.Usage.Output}
		errMsg, fail := "", ""
		var rest *Rest
		if status >= 300 {
			errMsg = provider.APIError(b, fmt.Sprintf("%d %s", status, http.StatusText(status)))
		}
		if status >= 400 {
			fail, rest = s.decideFailed(c, status, header, b)
			// the last of its provider's: a spare of that provider's
			// goes next to it, before another provider's
			lastOwn := !slices.ContainsFunc(cs[i+1:], func(n candidate) bool { return n.p.ID == c.p.ID })
			if next, refused, lapsed := us[c.p.ID].lapsed(c, status, b, lastOwn); lapsed {
				if len(next) > 0 {
					cs, last = slices.Insert(cs, i+1, next...), false // a spare goes next: the route isn't done
				}
				tried(status, errMsg, failAuth, rest, used)
				if refused != nil && last {
					// the call is the route's, recorded as it ends
					s.answerUserRefused(w, r, provider.Chat, &call, refused)
					return
				}
				continue // the next of its own, its spare, or another provider's
			}
			// any other account to be signed in again (lapsedTry), a
			// request with no user's included: the next, else told only
			// as a limit (lapsedAs), never the vendor's words, as a
			// drawing's is
			if lapsedTry(c, status, b) {
				if !last {
					tried(status, errMsg, fail, rest, used)
					continue
				}
				code, err := lapsedAs(c, status, errors.New(string(b)))
				tried(code, errMsg, fail, rest, used) // the route ends as the caller is told
				call.Status, call.Error = code, err.Error()
				writeError(w, provider.Chat, code, saidOf(w.Header(), err, nil))
				return
			}
			if !last && retryable(status, b) {
				tried(status, errMsg, fail, rest, used)
				skipped = append(skipped, fmt.Sprintf("%s: %s", c.label(), errMsg))
				continue
			}
		}
		last = true
		took := time.Since(start).Milliseconds() // before what magpie writes down of it (#1939)
		tried(status, errMsg, fail, rest, used)
		if status < 400 {
			servedCandidate(c, used.Input+used.Output)
		}
		var keyID, keyName string
		if c.p.Account == nil && c.p.Key != "" {
			keyID, keyName = provider.KeyID(c.p.Key), c.p.KeyName
		}
		call.Status, call.Error, call.Fallback = status, errMsg, strings.Join(skipped, "; ")
		call.Usage = Usage{Input: use.Usage.Input, Output: use.Usage.Output, Served: use.Model}
		appendUsage(r, usage.Record{RouteID: tr.ID, Time: start, Agent: who.agent, Via: who.via, Provider: c.p.ID, Host: c.p.Where(), Model: c.model, Requested: asked, Served: use.Model,
			ProviderKeyID: keyID, ProviderKeyName: keyName, ProviderAccount: accountOf(c.p),
			Input: use.Usage.Input, Output: use.Usage.Output, Millis: took, Status: status, Archive: call.archiveName()})
		ctype := header.Get("Content-Type")
		if ctype == "" || status < 300 {
			ctype = "application/json"
		}
		if status >= 400 {
			keepRetryOut(w.Header(), header, b)
			if status == http.StatusTooManyRequests && (len(us) > 0 || gu != nil) && !promptRefused(status, b) {
				// a bound user's 429 says only userLimitSaid, as a
				// turn's does (T-067), whichever provider's it is; the
				// vendor's words are the routing log's
				writeError(w, provider.Chat, status, userLimitSaid)
				return
			}
			b = hideAccountsBody(b) // the vendor's words, without the account
		}
		w.Header().Set("Content-Type", ctype)
		w.WriteHeader(status)
		w.Write(b)
		return
	}
}

// decideRefused is a System One call a decision provider answered with a
// failure: its status, headers and body, for a decision group's classifier
// to rest the one that failed as a chat's try would rest.
type decideRefused struct {
	err    error
	status int
	header http.Header
	body   []byte
}

func (e decideRefused) Error() string { return e.err.Error() }
func (e decideRefused) Unwrap() error { return e.err }

// askDecisionGroup is askClassifier for a decision group: its keys and
// accounts in the group's order, each asked as Jev is (askJev) until one
// answers, the one that failed resting as it would for a chat. ok is false
// when model names no decision group. Those a gateway key held to some
// accounts (ctx, askFor) may not use are left out, and so are those who's
// accounts (the group asking holds its classifier to) leave out; bound by
// user only the user's own of each member's provider are asked
// (groupUsers), as at /v1/systemone (serveDecisionGroup): never another
// user's.
func (s *Server) askDecisionGroup(ctx context.Context, wait time.Duration, who access.Identity, model string, intents []string, prev before, effort bool, text string) (v verdict, ok bool, err error) {
	if !provider.IsGroupRef(model) {
		return verdict{}, false, nil
	}
	g, ms, found := provider.FindGroup(model)
	if !found || !g.Decides() {
		return verdict{}, false, nil
	}
	g = g.Live()
	ms, _ = provider.PausedOut(g, ms, RouterAgent, "", ruleClock())
	cs, pl, ms := s.decideTries(g, ms)
	// held to the group's own accounts, if it is: no request carries a
	// caller here to hold (heldByGroup); and to who's, the accounts the
	// group asking holds its classifier to
	cs, pl = keepIn(cs, pl, func(c candidate) bool { return groupHeld(c, []provider.Group{g}) == "" && accountAllowed(who, c) })
	if caller := access.Caller(ctx); len(caller.Accounts) > 0 {
		caller.Models = nil // the group's own pick: its accounts hold it, not its models (magpieChose)
		var held bool
		if cs, pl, held = allowedCandidates(caller, cs, pl, nil); len(cs) == 0 && held {
			return verdict{}, true, callerRefused{errors.New(keyAccountsError(caller, model))}
		}
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://magpie/v1/systemone", nil)
	if err != nil {
		return verdict{}, true, err
	}
	askAsUser(ctx, r.Header)
	gu := s.groupUsersOf(r, ms, cs, pl)
	if gu != nil {
		if cs, _ = gu.begin(cs, pl); len(cs) == 0 && gu.refused != nil {
			return verdict{}, true, callerRefused{gu.refused}
		}
	} else {
		cs = probeOne(cs) // of those resting, only the one back soonest (#1799)
	}
	if len(cs) == 0 {
		return verdict{}, true, fmt.Errorf("no decision model of the group %s can be asked now", g.Name)
	}
	v, err = s.askDecideTries(ctx, wait, cs, intents, prev, effort, text, gu)
	return v, true, err
}

// askDecider is askClassifier for one decision provider's model: its keys
// or accounts in its routing's order (decideKeys), each asked until one
// answers, as a decision group's are. As at /v1/systemone
// (serveSystemOne), those a gateway key held to some accounts may not use
// are left out, and bound by user only the user's own are asked (usersOn,
// for ctx's key and user, askFor): never another user's. It is held to
// who's accounts too: those the group asking holds it to.
func (s *Server) askDecider(ctx context.Context, wait time.Duration, who access.Identity, p provider.Provider, model string, intents []string, prev before, effort bool, text string) (verdict, error) {
	cs, pl := s.decideKeys(p, model)
	cs, pl = keepIn(cs, pl, func(c candidate) bool { return accountAllowed(who, c) })
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://magpie/v1/systemone", nil)
	if err != nil {
		return verdict{}, err
	}
	askAsUser(ctx, r.Header)
	if caller, held := accountHolds(r); held {
		caller.Models = nil // the group's own pick: its accounts hold it, not its models (magpieChose)
		var kept bool
		if cs, pl, kept = allowedCandidates(caller, cs, pl, nil); len(cs) == 0 && kept {
			return verdict{}, callerRefused{errors.New(keyAccountsError(caller, p.ID+"/"+model))}
		}
	}
	own, _, u, err := s.usersOn(r, p, cs, pl)
	if err != nil {
		return verdict{}, callerRefused{err}
	}
	if u != nil {
		cs = own
	}
	cs = probeOne(cs) // of those resting, only the one back soonest (#1799)
	if len(cs) == 0 {
		return verdict{}, fmt.Errorf("no key or account of %s may be asked %s now", p.Name, model)
	}
	return s.askDecideTries(ctx, wait, cs, intents, prev, effort, text, nil)
}

// decisionsUnserved reports whether OpenAI's Decisions API turned a call
// to p away as one it doesn't serve the key at all, not for the key's
// money or load: a request it can't read (400, 422), a key, project or
// model it doesn't take there (403, 404, 405). The key's gpt-6-luna is
// then asked through chat as it was before (askClassifierIn), and its
// answer there lifts the rest the refusal put on the key (zyh6036 on
// X: every Codex turn went to the group's first member, gpt-6-luna
// itself, with no record of the classifier's calls).
func decisionsUnserved(p provider.Provider, status int, body []byte) bool {
	if p.DecideVia() != provider.ViaOpenAI {
		return false
	}
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed:
		return !quotaWords.Match(wordsOf(body))
	}
	return false
}

// decisionsOff is when each OpenAI key Decisions didn't serve
// (decisionsUnserved) is asked there again: until then its gpt-6-luna
// is asked through chat, not first at a route that turns it away.
var decisionsOff = struct {
	sync.Mutex
	until map[string]time.Time
}{until: map[string]time.Time{}}

// decisionsOffFor is how long a key Decisions didn't serve is asked
// through chat.
const decisionsOffFor = time.Hour

func decisionsKey(p provider.Provider) string { return p.ID + "|" + provider.KeyID(p.Key) }

// decisionsRefusedNow reports whether p's key is asked through chat for
// now (decisionsOff).
func decisionsRefusedNow(p provider.Provider) bool {
	decisionsOff.Lock()
	defer decisionsOff.Unlock()
	return time.Now().Before(decisionsOff.until[decisionsKey(p)])
}

func noteDecisionsRefused(p provider.Provider) {
	decisionsOff.Lock()
	defer decisionsOff.Unlock()
	decisionsOff.until[decisionsKey(p)] = time.Now().Add(decisionsOffFor)
}

// askDecideTries asks each of cs as Jev is (askJev) until one answers, the
// one that failed resting as it would for a chat; the last one's error
// when none does. Every try shares the one classifier's wait, as Settings
// says it is given, its failover included: a try each given the whole
// wait held a request N waits before routing it (Jason on Discord, a 2m
// hold). wait is that wait, or what a request has left of it (askWaited):
// a try cut off by less than the whole wait is not rested for it. A
// decision group's next provider is narrowed to its user's own as a
// failed ask hands on to it (gu, nil for none). as is the ask's own
// context, read for its user alone.
func (s *Server) askDecideTries(as context.Context, wait time.Duration, cs []candidate, intents []string, prev before, effort bool, text string, gu *groupUsers) (v verdict, err error) {
	full := classifyTimeout()
	// as names only the user its usage rows are kept for (decideFor), and
	// the key of that user's turn (withAskedKey), bound by session too,
	// whose group by_use and the user's usage count them in (T-095, T-102)
	user := decideFor(as)
	if f, ok := as.Value(askedForKey{}).(askedFor); ok && user == "" {
		user = f.user
	}
	ctx, cancel := context.WithTimeout(withAskedKey(context.WithValue(context.Background(), decideForKey{}, user), as), wait)
	defer cancel()
	for i := 0; i < len(cs); i++ {
		c := cs[i]
		if ctx.Err() != nil {
			break // the wait is spent: the rest are not asked, nor rested
		}
		if v, err = s.askJev(context.WithValue(ctx, decideSeat{}, c), wait, c.p, c.model, intents, prev, effort, text); err == nil {
			servedCandidate(c, 0)
			return v, nil
		}
		if errors.As(err, new(intentFailed)) || errors.As(err, new(effortFailed)) {
			// it answered, declining one question: the other's answer
			// holds, and another key of the same model would be asked
			// the same words
			servedCandidate(c, 0)
			return v, err
		}
		var refused decideRefused
		var answer answerError
		switch {
		case wait < full && ctx.Err() != nil && !errors.As(err, &refused) && !errors.As(err, &answer):
			// cut off by the request's wait running out, not its own
			return verdict{}, cutShort(c.p.Name+"/"+c.model, wait, full)
		case errors.As(err, &refused):
			s.decideFailed(c, refused.status, refused.header, refused.body)
		case errors.As(err, &answer), errors.Is(err, context.Canceled):
			// it answered, not in System One's shape: nothing to rest for
		default:
			s.decideFailed(c, http.StatusBadGateway, nil, []byte(err.Error()))
		}
		cs = gu.at(cs, i+1, nil)
	}
	return verdict{}, err
}
