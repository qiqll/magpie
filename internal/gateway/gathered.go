package gateway

import (
	"bytes"
	"cmp"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/provider"
)

// gathers is whether a request to p on proto that asked for one body is
// relayed streamed and given back whole (gathered) rather than translated:
// a plugin's account, which only streams, on Responses (plugins#112:
// translating it dropped the tools the vendor runs itself, Grok's x_search,
// so Grok answered without searching, and the response's tools and usage
// details). So is a Codex ChatGPT account's, as its streamed request is
// relayed already: translated, an input_audio part and a tool the
// translation has no case for (video_read) were dropped with a 200, a
// reasoning effort it doesn't know (persistent) was left out, and the
// whole reply said tools [] and no service_tier or reasoning (orfa1017 on
// X, gpt-6.3-astra). Relayed, the backend reads what it takes, turns away
// what it doesn't with its own 400, and its response is the reply. So is
// a ChatGPT API account's (Sign in with ChatGPT on OpenAI's API), which
// only streams too: translated, accomplish's video_read and its
// input_video_reference were dropped, tool_choice required with them, and
// the reply was a 200 saying tools [] and tool_choice auto where the same
// request streamed was OpenAI's 400. Qoder, which magpie also signs in to
// itself, is translated as before. Messages isn't gathered, as its stream
// has no event that holds the whole reply.
func gathers(p provider.Provider, proto provider.Protocol, body []byte) bool {
	if proto != provider.Responses || streamOf(body) || p.Account == nil || !p.Account.Stream {
		return false
	}
	return p.IsPlugin() || chatGPTAccount(p)
}

// chatGPTAccount is whether p is a ChatGPT sign-in that magpie asks on a
// Responses API itself: a Codex account (the ChatGPT backend) or a
// ChatGPT API one (OpenAI's API). Its gathered reply's failure is told as
// the translation told it (toldWhole), and a reply without object or
// status gets them (withResponseObject).
func chatGPTAccount(p provider.Provider) bool {
	return p.Account != nil && (p.Account.Agent == "codex" || p.Account.Agent == provider.ChatGPTAPIID)
}

// gathered holds a relayed Responses stream that the client asked for
// whole, and gives the client the response the stream ends with.
type gathered struct {
	h      http.Header
	status int
	buf    bytes.Buffer
	// capped: the max_output_tokens the client asked, for a reply that
	// stopped at it with no end said (endsAtProbeCap)
	capped int
	// compact: a /responses/compact asked of an account with Codex's
	// compaction_trigger (responses_compact.go); the reply is the
	// response.compaction, kept (its input's user messages) first
	compact bool
	kept    []json.RawMessage
}

// compacted writes resp to w as a /responses/compact's reply
// (compactionReply), or a 502 when it sealed nothing.
func (g *gathered) compacted(w http.ResponseWriter, p provider.Provider, resp json.RawMessage) (int, string) {
	b, ok := compactionReply(resp, g.kept)
	if !ok {
		msg := p.Name + ": the compaction_trigger was answered without a compaction item"
		return writeError(w, provider.Responses, 502, msg), msg
	}
	for _, k := range []string{"Request-Id", "X-Request-Id"} {
		if v := g.h.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write(b)
	return http.StatusOK, ""
}

func (g *gathered) Header() http.Header         { return g.h }
func (g *gathered) WriteHeader(status int)      { g.status = status }
func (g *gathered) Write(b []byte) (int, error) { return g.buf.Write(b) }

// finish writes the reply to w: the response of the stream's
// response.completed (or response.incomplete), its output filled from the
// stream's items, or else its text, when the event left it empty.
// A reply that came whole goes as it came, but a ChatGPT account's reply
// missing `object` or `status` has them filled in (withResponseObject,
// which re-encodes it). A ChatGPT account's stream that failed is told as
// the translation tells it (toldWhole); another stream that failed, or one
// that ended before saying its reply had, is a 502, as a translated one is
// (TestNonStreamEndedShort), never an empty 200 — unless a short probe's
// reply stopped at its own small limit (endsAtProbeCap): its response as
// the stream began it, incomplete at max_output_tokens.
func (g *gathered) finish(w http.ResponseWriter, p provider.Provider, sse bool, cut string, failed string) (int, string) {
	if !sse {
		if g.compact && g.status == http.StatusOK {
			return g.compacted(w, p, g.buf.Bytes())
		}
		for k, vs := range g.h {
			w.Header()[k] = vs
		}
		w.WriteHeader(g.status)
		w.Write(g.buf.Bytes())
		return g.status, failed
	}
	var resp, begun json.RawMessage // begun: the response as the stream began it
	spent := false                  // a delta of the reply's came (endsAtProbeCap)
	items := map[int]json.RawMessage{}
	var text strings.Builder // the reply's text, for a stream with no items
	streamErr := ""
	failData := "" // the event that failed the reply, as it came
	readSSE(bytes.NewReader(g.buf.Bytes()), func(event, data string) error {
		var e struct {
			Type        string          `json:"type"`
			Response    json.RawMessage `json:"response"`
			Item        json.RawMessage `json:"item"`
			OutputIndex int             `json:"output_index"`
			Delta       string          `json:"delta"`
		}
		if json.Unmarshal([]byte(data), &e) != nil {
			return nil
		}
		if e.Type == "" {
			e.Type = event
		}
		if strings.HasSuffix(e.Type, ".delta") {
			spent = true
		}
		switch e.Type {
		case "response.created", "response.in_progress":
			begun = e.Response
		case "response.output_text.delta":
			text.WriteString(e.Delta)
		case "response.output_item.done":
			if len(e.Item) > 0 {
				items[e.OutputIndex] = e.Item
			}
		case "response.completed", "response.incomplete":
			if terminatedFailed(e.Response) {
				// a terminal event whose response is a failure (status
				// "failed" or an error on it), which the translation reads
				// as one too (responsesDecoder, #1933)
				streamErr = provider.APIError([]byte(data), "upstream stream failed")
				failData = data
			} else {
				resp = e.Response
			}
		case "response.failed", "error":
			streamErr = provider.APIError([]byte(data), "upstream stream failed")
			failData = data
		}
		return nil
	})
	if (len(resp) == 0 || resp[0] != '{') && streamErr == "" && cut == "" && failed == "" &&
		len(begun) > 0 && begun[0] == '{' && endsAtProbeCap(provider.Responses, g.capped, spent) {
		resp = incompleteAtLength(begun)
	}
	if len(resp) == 0 || resp[0] != '{' {
		msg := failed
		switch {
		case streamErr != "" && chatGPTAccount(p):
			return toldWhole(w, p, failData)
		case streamErr != "":
			msg = p.Name + ": " + streamErr
		case cut != "":
			msg = cut
		case msg == "":
			msg = p.Name + ": the reply ended before it was complete"
		}
		return writeError(w, provider.Responses, 502, msg), msg
	}
	if len(items) == 0 && text.Len() > 0 {
		msg, _ := json.Marshal(map[string]any{"type": "message", "id": "msg_" + newID(), "role": "assistant", "status": "completed",
			"content": []any{map[string]any{"type": "output_text", "text": text.String(), "annotations": []any{}}}})
		items[0] = msg
	}
	resp = withStreamedOutput(resp, items)
	if chatGPTAccount(p) {
		resp = withResponseObject(resp)
	}
	if g.compact {
		return g.compacted(w, p, resp)
	}
	for _, k := range []string{"Request-Id", "X-Request-Id"} {
		if v := g.h.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write(resp)
	return http.StatusOK, ""
}

// terminatedFailed says a terminal event's response is a failure: its
// status is "failed", or it carries an error that isn't null. A whole
// reply has an error member, null when it went well.
func terminatedFailed(resp json.RawMessage) bool {
	if len(resp) == 0 {
		return false
	}
	if gjson.GetBytes(resp, "status").String() == "failed" {
		return true
	}
	e := gjson.GetBytes(resp, "error")
	return e.Exists() && e.Type != gjson.Null
}

// incompleteAtLength is a response as its stream began it, made the
// response.incomplete a reply stopped at its max_output_tokens ends with.
func incompleteAtLength(begun json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(begun, &m) != nil {
		return nil
	}
	m["status"] = json.RawMessage(`"incomplete"`)
	m["incomplete_details"] = json.RawMessage(`{"reason":"max_output_tokens"}`)
	b, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	return b
}

// withStreamedOutput is resp with the stream's items as its output when
// its own output is missing or empty.
func withStreamedOutput(resp json.RawMessage, items map[int]json.RawMessage) json.RawMessage {
	if len(items) == 0 {
		return resp
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(resp, &m) != nil {
		return resp
	}
	var out []json.RawMessage
	if json.Unmarshal(m["output"], &out) == nil && len(out) > 0 {
		return resp
	}
	idx := make([]int, 0, len(items))
	for i := range items {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	out = out[:0]
	for _, i := range idx {
		out = append(out, items[i])
	}
	b, err := json.Marshal(out)
	if err != nil {
		return resp
	}
	m["output"] = b
	if nb, err := json.Marshal(m); err == nil {
		return nb
	}
	return resp
}

// toldWhole tells a client answered whole the failure a ChatGPT account's
// stream (chatGPTAccount) ended with (data, its response.failed or error
// event) as the translation of the same request told it before these were
// gathered (translate): a request the backend refused as its own fault
// (requestRefused: an access program the workspace hasn't got) is a 400
// with its code and param, asked nowhere else; its safety filter's
// refusal (filterRefused: cyber_policy, #3274) is a refusal, the next
// account asked and nobody rested; anything else is the status its words
// would have come with, and when its limit renews said. Gathered as a 502,
// the first was asked again and the second rested every account but the
// last.
func toldWhole(w http.ResponseWriter, p provider.Provider, data string) (int, string) {
	var ev struct {
		Message  json.RawMessage `json:"message"`
		Error    json.RawMessage `json:"error"`
		Response struct {
			Error json.RawMessage `json:"error"`
		} `json:"response"`
	}
	json.Unmarshal([]byte(data), &ev)
	// an upstream may carry error / response.error as a JSON string rather
	// than an object (#10849): both are decoded as raw JSON so a string
	// error is never discarded in favour of scanning the full event (which
	// can hold the caller's instructions)
	msg := ""
	for _, raw := range []json.RawMessage{ev.Response.Error, ev.Error} {
		if !carries(raw) {
			continue
		}
		var str string
		if json.Unmarshal(raw, &str) == nil {
			if str = strings.TrimSpace(str); str != "" {
				msg = str
				break
			}
			continue
		}
		var e struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &e) == nil {
			if m := strings.TrimSpace(e.Message); m != "" {
				msg = m
				break
			}
		}
	}
	if msg == "" {
		var str string
		if json.Unmarshal(ev.Message, &str) == nil {
			msg = strings.TrimSpace(str)
		}
	}
	msg = cmp.Or(msg, streamErrorText(data, ev.Response.Error, ev.Error))
	status, said := requestRefused(data)
	_, fs, fsaid := filterRefused(data)
	if status == 0 {
		status, said = fs, fsaid
	}
	if status == 0 {
		// as the decoder reads a stream's error (translate, #4855)
		status = namedEventStatus(data)
	}
	if c := gjson.GetBytes(said, "error.code").String(); c != "" {
		e, _ := json.Marshal(map[string]string{"code": c, "message": msg})
		if note, ok := policyRefusal(e); ok {
			w.Header().Set(refusedHeader, note)
		}
	}
	resetsOn(w, saidResets(data, time.Now()))
	return writeVendorError(w, provider.Responses, cmp.Or(status, streamStatus(msg)), p.Name+": "+msg, said), msg
}

// withResponseObject is a gathered response with the object and status a
// whole Responses reply carries, where the stream's own left them out.
func withResponseObject(resp json.RawMessage) json.RawMessage {
	add := map[string]any{}
	if !gjson.GetBytes(resp, "object").Exists() {
		add["object"] = "response"
	}
	if !gjson.GetBytes(resp, "status").Exists() {
		add["status"] = "completed"
		if gjson.GetBytes(resp, "incomplete_details").IsObject() {
			add["status"] = "incomplete"
		}
	}
	if len(add) == 0 {
		return resp
	}
	return withFields(resp, add)
}
