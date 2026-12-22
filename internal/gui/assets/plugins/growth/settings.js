// Settings › Growth policy (T-078, T-130): how far a subscription account
// added to magpie lately is used, by the days since its first use. The
// policies are listed on the left: magpie's own (read only, each can be
// copied) and the user's, one of them the default every account is held
// by. The one picked is edited on the right: a ramp (start %, days to
// 100%) or stages (a row each: the day it starts on, the window it holds
// and the share). Its chart is each day's shares as the gateway holds an
// account to them, asked of POST /api/growth/preview (the same function
// the gateway reads), never worked out here, with each account marked on
// its day. A policy counts its days on the calendar or by use (countDays
// "used", T-134: only the days the gateway served the account): magpie's
// own ramps and a new policy by use, one of the user's saved before as it
// was saved. Every change is a draft, saved whole through
// settings/growth-policies. Run after app.js, whose helpers it shares
// (el, input, segs, api, writingPrefs, status), and before start.js draws
// Settings.

// growthDraft is the user's policies and the default as edited, null
// while they are the saved ones; growthSel the policy shown.
let growthDraft = null, growthErr = "", growthSel = null;
// growthChart is the last chart asked for: its policy (key), what came
// back, and the box it is drawn in; usesOf each policy's In use as it
// last came back, by its id, kept while its numbers are edited or another
// is shown, as what picked it doesn't change with them (T-144)
const growthChart = { key: "", want: "", data: null, err: "", box: null, timer: 0, ro: null, day: -1, asked: 0, usesOf: new Map() };
const GROWTH_WINDOWS = [["5h", "5 hours"], ["7d", "7 days"]];
const GROWTH_BUILTIN = { standard: "Standard", gentle: "Gentle", cautious: "Cautious", off: "Off" };
const GROWTH_SVG = "http://www.w3.org/2000/svg";
// what the page says under its name, in each language through t(); it
// says magpie's own count the days used (T-151)
const GROWTH_SAYS = "A subscription account added to magpie is held to a share of its windows that grows with its days, counted from its first use (the first request its vendor served through magpie; one not used yet is on day 0), and routing goes on to your other accounts until the window renews. magpie's own policies count only the days the gateway served the account (one magpie sends no requests for counts calendar days), so an idle one stays on its day; one of yours counts as it says. The default policy holds every subscription that picked none; a subscription can pick another in its editor. An account added before magpie kept the day is never held, and a cap you set on an account or a window comes first.";

const growthName = (p) => (p.builtin ? t(GROWTH_BUILTIN[p.id] || p.name) : p.name);
// a plan type as an account's plan is looked up by (settings.PlanKey): the
// policy's caps by plan (T-366) and the providers' own lists are named so
const growthPlanKey = (plan) => String(plan).trim().replace(/\s+/g, " ").toLowerCase();
// a policy of the user's as the inputs hold it: numbers as typed
const growthEditable = (p) => ({
  id: p.id, name: p.name, kind: p.kind, start: String(p.start ?? ""), days: String(p.days ?? ""), countDays: p.countDays || "",
  sessions: p.sessions == null ? "" : String(p.sessions),
  sessionsByPlan: Object.fromEntries(Object.entries(p.sessionsByPlan || {}).map(([k, v]) => [growthPlanKey(k), v == null ? "" : String(v)])),
  stages: (p.stages || []).map((g) => ({ from: String(g.from), window: g.window, cap: String(g.cap) })),
});

function growthSaved(s) {
  const all = s.growthPolicyList || [];
  return { own: all.filter((p) => !p.builtin).map(growthEditable), def: s.growthInEffect || "standard" };
}

// growthCounted is how p counts its days, as the API takes it: countDays
// "used" for the days used, nothing for the calendar's, as every policy
// saved before T-134 has it
const growthCounted = (p) => (p.countDays === "used" ? { countDays: "used" } : {});

// growthOut is a policy as the API takes it, or the reason it can't be,
// in the page's language
function growthOut(p) {
  if (p.builtin) return [{ id: p.id, name: p.name, kind: p.kind, start: p.start, days: p.days, builtin: true }];
  const name = p.name.trim();
  if (!name) return [null, t("A policy needs a name")];
  if ([...name].length > 64) return [null, t("A policy's name is up to 64 characters")];
  // the conversations one account is held to at once (T-335): empty for
  // none, 1 to 100 (provider GrowthSessionsMost); and by plan type (T-366):
  // empty follows the policy's own, 1 to 100
  const ses = String(p.sessions ?? "").trim();
  if (ses !== "" && (!/^\d+$/.test(ses) || +ses < 1 || +ses > 100)) {
    return [null, t("Conversations at once are 1 to 100, or none")];
  }
  const byPlan = {};
  for (const [plan, raw] of Object.entries(p.sessionsByPlan || {})) {
    const v = String(raw ?? "").trim();
    if (v === "") continue;
    if (!/^\d+$/.test(v) || +v < 1 || +v > 100) {
      return [null, t("{plan}: conversations at once are 1 to 100, or empty to follow the policy's", { plan })];
    }
    byPlan[plan] = +v;
  }
  const cap = { ...(ses === "" ? {} : { sessions: +ses }), ...(Object.keys(byPlan).length ? { sessionsByPlan: byPlan } : {}) };
  if (p.kind === "ramp") {
    if (!/^\d+$/.test(p.start) || +p.start < 1 || +p.start > 99 || !/^\d+$/.test(p.days) || +p.days < 1 || +p.days > 365) {
      return [null, t("A ramp starts at 1% to 99% and reaches 100% in 1 to 365 days")];
    }
    return [{ id: p.id, name, kind: "ramp", start: +p.start, days: +p.days, ...growthCounted(p), ...cap }];
  }
  const stages = [], seen = new Set();
  for (const g of p.stages) {
    if (!/^\d+$/.test(g.from) || +g.from > 365 || !/^\d+$/.test(g.cap) || +g.cap < 1 || +g.cap > 99) {
      return [null, t("Each stage starts on a day from 0 to 365 and holds its window at 1% to 99%")];
    }
    if (seen.has(+g.from + g.window)) return [null, t("Two stages hold the same window from one day")];
    seen.add(+g.from + g.window);
    stages.push({ from: +g.from, window: g.window, cap: +g.cap });
  }
  return [{ id: p.id, name, kind: "stages", stages, ...growthCounted(p), ...cap }];
}

// growthWhy is why the server refused a policy, in the page's language:
// the rule its code names (settings.GrowthError, T-139), or what the
// server said, as it said it, for a code this page doesn't know
function growthWhy(e) {
  const v = e.growth || {};
  const win = GROWTH_WINDOWS.find(([id]) => id === v.window);
  const said = {
    stage_day: () => t("Each stage starts on a day from 0 to 365 and holds its window at 1% to 99%"),
    stage_cap: () => t("Each stage starts on a day from 0 to 365 and holds its window at 1% to 99%"),
    stage_window: () => t("A stage holds the 5 hours or the 7 days, not {got}", v),
    stage_twice: () => t("Two stages hold the {window} from day {day}", { ...v, window: win ? t(win[1]) : v.window }),
    builtin: () => t("{id} is one of magpie's own policies, which can't be changed: copy it and change the copy", { id: GROWTH_BUILTIN[v.id] ? t(GROWTH_BUILTIN[v.id]) : v.id }),
    id: () => t("A policy's id is up to 64 letters, digits, - and _, not {got}", v),
    id_twice: () => t("Two policies have the id {id}", v),
    name_needed: () => t("A policy needs a name"),
    name_long: () => t("A policy's name is up to 64 characters"),
    name_twice: () => t("Two policies are named {name}", v),
    default_gone: () => t("The default policy ({id}) is gone: make another policy the default", v),
    count_days: () => t("A policy counts calendar days or the days used, not {got}", v),
    ramp_start: () => t("A ramp starts at 1% to 99% and reaches 100% in 1 to 365 days"),
    ramp_days: () => t("A ramp starts at 1% to 99% and reaches 100% in 1 to 365 days"),
    kind: () => t("A policy ramps or has stages, not {got}", v),
    sessions: () => t("Conversations at once are 1 to 100, or none"),
    sessions_plan: () => t("{plan}: conversations at once are 1 to 100, or empty to follow the policy's", v),
    sessions_plan_name: () => t("A plan type with its own limit needs a name"),
    sessions_plan_long: () => t("A plan type is up to 64 characters"),
    sessions_plan_twice: () => t("The plan type {plan} has two limits: leave one of {first} and {plan}", v),
    unreadable: () => t("magpie can't read {path}, so what it holds is unknown: {why}", { path: v.path, why: v.cause }),
    picked: () => t("{subs} picked the policy {policy}: pick another in its editor, or on its account's row, before deleting this one", v),
    picks_unreadable: () => t("magpie can't read which subscriptions picked a policy, so none is deleted: {why}", { why: v.cause }),
  }[v.growth];
  return said ? said() : e.message;
}

function growthSummary(p) {
  const said = p.kind === "ramp" ? t("{start}% to 100% in {days} days", { start: p.start, days: p.days })
    : p.kind === "stages" ? (p.stages.length === 1 ? t("1 stage") : t("{n} stages", { n: p.stages.length }))
    : t("Holds nothing");
  const both = p.kind !== "off" && p.countDays === "used" ? t("{said} · days used", { said }) : said;
  return p.kind !== "off" && p.sessions ? t("{said} · {n} at once", { said: both, n: p.sessions }) : both;
}

// a name no policy has: name, or name 2, name 3…
function growthFreeName(all, name) {
  const taken = new Set(all.map((p) => growthName(p).trim().toLowerCase()));
  for (const b of Object.values(GROWTH_BUILTIN)) taken.add(b.toLowerCase());
  const cut = (s, room) => [...s].slice(0, 64 - room).join("");
  let out = cut(name, 0);
  for (let n = 2; taken.has(out.toLowerCase()); n++) out = `${cut(name, String(n).length + 1)} ${n}`;
  return out;
}

const growthFreeID = (all) => {
  let id = "p-" + Date.now().toString(36);
  for (let n = 2; all.some((p) => p.id === id); n++) id = `p-${Date.now().toString(36)}-${n}`;
  return id;
};

function renderGrowth(s) {
  const box = $("#growthList");
  const d = growthDraft || growthSaved(s);
  const builtins = (s.growthPolicyList || []).filter((p) => p.builtin);
  const all = [...builtins, ...d.own];
  const cur = all.find((p) => p.id === growthSel) || all.find((p) => p.id === d.def) || all[0];
  const redraw = () => renderGrowth(prefs);
  // an edit lights Save and Discard as it is typed, before any redraw
  const edit = () => {
    growthDraft = d;
    if (growthErr) {
      growthErr = "";
      const sub = box.querySelector(".growth-head .sub");
      sub.classList.remove("err");
      sub.textContent = t(GROWTH_SAYS);
    }
    for (const b of box.querySelectorAll(".growth-save, .growth-discard")) b.disabled = false;
    growthAsk(cur);
  };
  box.replaceChildren();

  const head = el("div", "row pref growth-head");
  const who = el("div", "who");
  who.append(el("div", "name", t("New accounts are used gently")),
    el("div", "sub" + (growthErr ? " err" : ""), growthErr || t(GROWTH_SAYS)));
  head.append(who);
  box.append(head);
  if (!cur) return box.append(growthIdleRow(s), growthPlansRow(s), growthSharesRow(s), growthMixRow(s));
  // the saved policies' chart is asked again on each draw: its accounts'
  // days move on while the page stays open (review L4)
  if (!growthDraft) growthChart.key = "";

  const wrap = el("div", "row pref gp");
  const side = el("div", "gp-side");
  const list = el("div", "gp-list");
  list.setAttribute("role", "group");
  list.setAttribute("aria-label", t("Growth policies"));
  for (const p of all) {
    const item = el("button", "gp-item" + (p === cur ? " on" : ""));
    item.type = "button";
    item.dataset.id = p.id;
    item.setAttribute("aria-pressed", String(p === cur));
    const top = el("span", "gp-top");
    top.append(el("span", "gp-name", growthName(p)));
    if (p.id === d.def) top.append(el("span", "gp-tag def", t("Default")));
    else if (p.builtin) top.append(el("span", "gp-tag", t("Built in")));
    item.append(top, el("span", "gp-sum", growthSummary(p)));
    item.onclick = () => { growthSel = p.id; redraw(); };
    list.append(item);
  }
  const add = el("button", "text growth-new", t("New policy"));
  add.type = "button";
  add.onclick = () => {
    const p = { id: growthFreeID(all), name: growthFreeName(all, t("New policy")), kind: "ramp", start: "50", days: "14", countDays: "used", stages: [] };
    d.own.push(p);
    growthSel = p.id;
    edit();
    redraw();
    box.querySelector(".growth-name")?.select();
  };
  side.append(list, add);

  const main = el("div", "gp-main");
  main.append(growthEditor(cur, d, all, edit, redraw));
  const chart = el("div", "gp-chart");
  growthChart.box = chart;
  growthChart.ro?.disconnect();
  let seenW = 0;
  growthChart.ro = new ResizeObserver(() => {
    if (chart.isConnected && Math.abs(chart.clientWidth - seenW) > 1) { seenW = chart.clientWidth; growthDraw(); }
  });
  growthChart.ro.observe(chart);
  main.append(chart, growthLegend(), growthTable());
  wrap.append(side, main);
  box.append(wrap);
  growthAsk(cur);

  const foot = el("div", "row pref growth-foot");
  const fw = el("div", "who");
  const inUse = all.find((p) => p.id === d.def);
  // the subscriptions the policy shown holds, as growth/preview tells them
  // (T-131): filled in as its chart comes back (growthUseFill)
  fw.append(el("div", "name", t("In use")), el("div", "gp-note growth-inuse", t("{name} is the default: a subscription that picked no policy follows it", { name: inUse ? growthName(inUse) : t("Standard") })), el("div", "gp-note growth-uses"));
  const fv = el("div", "val");
  const save = el("button", "text growth-save", t("Save"));
  save.type = "button";
  save.disabled = !growthDraft;
  save.onclick = () => {
    const out = [], names = new Set(builtins.map((b) => growthName(b).toLowerCase()).concat(Object.values(GROWTH_BUILTIN).map((n) => n.toLowerCase())));
    for (const p of d.own) {
      const [o, why] = growthOut(p);
      if (!o) { growthErr = `${p.name.trim() || t("A policy")}: ${why}`; growthSel = p.id; return redraw(); }
      if (names.has(o.name.toLowerCase())) { growthErr = t("Two policies are named {name}", { name: o.name }); growthSel = p.id; return redraw(); }
      names.add(o.name.toLowerCase());
      out.push(o);
    }
    writingPrefs(api("settings/growth-policies", { policies: out, default: d.def }))
      .then((ns) => { growthDraft = null; growthErr = ""; prefs = state.settings = ns; renderSettings(); status(t("Saved"), "ok", 1500); })
      .catch((e) => { growthErr = t("magpie didn't save the policies: {why}", { why: growthWhy(e) }); redraw(); });
  };
  const discard = el("button", "text growth-discard", t("Discard"));
  discard.type = "button";
  discard.disabled = !growthDraft;
  discard.onclick = () => { growthDraft = null; growthErr = ""; redraw(); };
  fv.append(save, discard);
  foot.append(fw, fv);
  box.append(foot, growthIdleRow(s), growthSessionsHardRow(s), growthWarmupRow(s), growthCompressRow(s), growthPlansRow(s), growthSharesRow(s), growthMixRow(s));
}

// growthIdleRow is how long a user bound to a provider's accounts (the
// gateway bound by user) may send it nothing before they are let go of it
// (T-242), saved at once (settings/bind-idle) apart from the policies'
// draft: empty for the default. An account can have its own time, on its
// card in Models › Accounts (accountbindidle), which comes first.
function growthIdleRow(s) {
  const def = s.bindIdleDefault || 60, most = s.bindIdleMost || 720;
  const row = el("div", "row pref growth-idle");
  const who = el("div", "who");
  who.append(el("div", "name", t("Let go of an idle user's accounts after")),
    el("div", "sub", t("With the gateway bound by user, a user that sends a provider nothing this long lets go of its accounts there, for other users to take, and is bound afresh on its next request. Empty is {n} hours. An account can have a time of its own on its card in Models › Accounts, which comes first.", { n: def })));
  const val = el("div", "val");
  const hours = input(s.bindIdleHours == null ? "" : String(s.bindIdleHours), String(def), "number");
  hours.classList.add("growth-idle-hours");
  hours.min = "1";
  hours.max = String(most);
  hours.step = "1";
  hours.setAttribute("aria-label", t("Hours before an idle user's accounts are let go"));
  // what was last sent, saved or on its way, for a refused time to put
  // back: a save not yet answered is the field's value already
  let sent = hours.value;
  hours.onchange = () => {
    const v = hours.value.trim();
    if (v !== "" && (!/^\d+$/.test(v) || +v < 1 || +v > most)) {
      status(t("An idle user's accounts are let go after 1 to {n} hours", { n: most }), "err");
      hours.value = sent;
      return;
    }
    const was = sent;
    sent = v;
    writingPrefs(api("settings/bind-idle", { hours: v === "" ? null : +v }))
      .then((ns) => { prefs = state.settings = ns; status(t("Saved"), "ok", 1500); }, (e) => { if (sent === v) { sent = was; hours.value = was; } statusErr(e); });
  };
  val.append(hours, el("span", "growth-idle-unit", t("hours")));
  row.append(who, val);
  return row;
}

// growthSessionsHardRow is the most conversations a subscription account
// runs at once, whatever its growth policy (T-346), saved at once
// (settings/sessions-hard) apart from the policies' draft: empty for none.
// Past it a conversation that would start there is answered 429, never
// queued and never started on the account; an account done ramping up, one
// whose ramp was skipped and one with a cap of its own are held alike,
// unlike a policy's Sessions (T-335), which lets all three go.
function growthSessionsHardRow(s) {
  const least = s.sessionsHardFewest || 1, most = s.sessionsHardMost || 100;
  const row = el("div", "row pref growth-sessions-hard");
  const who = el("div", "who");
  who.append(el("div", "name", t("Conversations at once on each account (hard)")),
    el("div", "sub", t("Each subscription account runs at most this many conversations at once, whatever its growth policy: a new one that would start on an account already at it is refused with 429, never queued and never started there. Empty is no limit, as before. An account done ramping up, one whose ramp-up was skipped and one with a cap of its own are held alike.")));
  const val = el("div", "val");
  const n = input(s.sessionsHard == null ? "" : String(s.sessionsHard), "", "number");
  n.classList.add("growth-sessions-hard-n");
  n.min = String(least);
  n.max = String(most);
  n.step = "1";
  n.setAttribute("aria-label", t("Most conversations an account runs at once"));
  // what was last sent, saved or on its way, for a refused number to put back
  let sent = n.value;
  n.onchange = () => {
    const v = n.value.trim();
    if (v !== "" && (!/^\d+$/.test(v) || +v < least || +v > most)) {
      status(t("Conversations at once are 1 to 100, or none"), "err");
      n.value = sent;
      return;
    }
    const was = sent;
    sent = v;
    writingPrefs(api("settings/sessions-hard", { cap: v === "" ? null : +v }))
      .then((ns) => { prefs = state.settings = ns; status(t("Saved"), "ok", 1500); }, (e) => { if (sent === v) { sent = was; n.value = was; } statusErr(e); });
  };
  val.append(n);
  row.append(who, val);
  return row;
}

// growthWarmupRow is how long a new subscription account warms up
// (T-354), saved at once (settings/account-warmup) apart from the
// policies' draft: empty for none. While it warms, a conversation that
// reaches magpie with a long history already (100K tokens or more) starts
// on a warmed account instead, when one can take it; a new conversation
// still starts there and grows on it.
function growthWarmupRow(s) {
  const least = s.newAccountWarmupFewest || 1, most = s.newAccountWarmupMost || 720;
  const row = el("div", "row pref growth-warmup");
  const who = el("div", "who");
  who.append(el("div", "name", t("New account warm-up (hours)")),
    el("div", "sub", t("For this many hours after its first request, a subscription account isn't given a conversation that already carries a long history (100K tokens or more): that goes to a warmed account when one can take it. New conversations still start on it and grow there. Empty is no warm-up, as before.")));
  const val = el("div", "val");
  const n = input(s.newAccountWarmupHours == null ? "" : String(s.newAccountWarmupHours), "", "number");
  n.classList.add("growth-warmup-n");
  n.min = String(least);
  n.max = String(most);
  n.step = "1";
  n.setAttribute("aria-label", t("Hours a new account warms up"));
  let sent = n.value;
  n.onchange = () => {
    const v = n.value.trim();
    if (v !== "" && (!/^\d+$/.test(v) || +v < least || +v > most)) {
      status(t("Warm-up is 1 to {n} hours, or none", { n: most }), "err");
      n.value = sent;
      return;
    }
    const was = sent;
    sent = v;
    writingPrefs(api("settings/account-warmup", { hours: v === "" ? null : +v }))
      .then((ns) => { prefs = state.settings = ns; status(t("Saved"), "ok", 1500); }, (e) => { if (sent === v) { sent = was; n.value = was; } statusErr(e); });
  };
  val.append(n);
  row.append(who, val);
  return row;
}

// growthCompressRow turns on the compression of a foreign conversation
// (T-358): a long conversation this account never answered is first
// compressed by an API key model into a Claude Code session of the
// account's own, its summary and the last few turns, so the account never
// receives someone else's history whole. The model is one of the API key
// providers' models (compressChoices); turning it on with none picked
// takes the cheapest, and the server says which. The number beside it is
// where the compression starts (T-359): any whole number of tokens, the
// three sizes offered, empty for 100K, saved at once with the switch and
// its model. Off leaves every request as it is.
function growthCompressRow(s) {
  const row = el("div", "row pref growth-compress");
  const who = el("div", "who");
  who.append(el("div", "name", t("Compress conversations that began elsewhere")),
    el("div", "sub", t("On, a conversation this account never answered that arrives with a long history is first compressed by an API key model into a Claude Code session of the account's own, the summary and the last few turns, so the account never receives someone else's history whole. The number beside the switch is the size it starts at: 50K, 100K or 150K as the list offers, or any whole number of tokens, empty for 100K. It counts the conversation's own text, its system prompt and messages, never the tools' schemas. Off sends every request as before. The conversation's text goes to that model: pick a cheap one of your own.")));
  const val = el("div", "val");
  // the tokens a conversation already carries when it is compressed: the
  // user's own, empty for the default 100K (its placeholder)
  const from = input(s.compressFrom == null ? "" : String(s.compressFrom), "100000", "number");
  from.classList.add("growth-compress-from");
  from.min = "1";
  from.step = "1";
  from.setAttribute("aria-label", t("Tokens a conversation is compressed from"));
  from.setAttribute("list", "growth-compress-sizes");
  const sizes = el("datalist");
  sizes.id = "growth-compress-sizes";
  for (const n of [50_000, 100_000, 150_000]) {
    const o = el("option");
    o.value = String(n);
    sizes.append(o);
  }
  const sel = el("select", "growth-compress-model");
  sel.setAttribute("aria-label", t("Model the compression goes through"));
  const auto = el("option", "", t("Automatic · the cheapest API key model"));
  auto.value = "";
  sel.append(auto);
  for (const c of s.compressChoices || []) {
    const o = el("option", "", c.name + (c.providerName ? " · " + c.providerName : ""));
    o.value = c.id;
    sel.append(o);
  }
  sel.value = s.compressModel || "";
  // on is the switch as saved, not as the row was drawn: a model picked
  // after it was turned on is saved with it on (the row's s is stale then).
  // Every save sends the row's whole state — switch, model, threshold — so
  // two edits made one after the other never write a stale one of the
  // other back, and each save waits for the one before it (chain).
  let on = !!s.compressForeign, sent = s.compressModel || "", kept = s.compressFrom == null ? "" : String(s.compressFrom);
  let chain = Promise.resolve();
  const send = (body) => {
    const p = chain.then(() => writingPrefs(api("settings/compress-foreign", body)), () => writingPrefs(api("settings/compress-foreign", body)));
    chain = p.catch(() => {});
    return p;
  };
  const took = (ns) => {
    prefs = state.settings = ns;
    on = !!ns.compressForeign;
    sent = ns.compressModel || "";
    sel.value = sent;
    kept = ns.compressFrom == null ? "" : String(ns.compressFrom);
    if (from.value !== kept) from.value = kept;
  };
  const save = (want) => {
    on = want;
    sent = sel.value;
    return send({ on, model: sent, from: kept === "" ? null : +kept })
      .then((ns) => { took(ns); status(t("Saved"), "ok", 1500); }, statusErr);
  };
  sel.onchange = () => save(on);
  // the threshold, saved with the switch and its model as they are now;
  // empty is the default, and anything but a whole number above 0 is said
  // and put back. A number input reads "" for text it can't parse ("5e",
  // "-"): that is not an empty box, and must not clear the saved size.
  from.onchange = () => {
    const v = from.value.trim();
    if (v === "" && from.validity?.badInput) {
      status(t("The compression starts at a whole number of tokens above 0, or empty for 100K"), "err");
      from.value = kept;
      return;
    }
    if (v !== "" && (!/^\d+$/.test(v) || !Number.isSafeInteger(+v) || +v < 1)) {
      status(t("The compression starts at a whole number of tokens above 0, or empty for 100K"), "err");
      from.value = kept;
      return;
    }
    kept = v;
    send({ on, model: sent, from: v === "" ? null : +v })
      .then((ns) => { took(ns); status(t("Saved"), "ok", 1500); }, statusErr);
  };
  const seg = segs([["off", t("Off")], ["on", t("On")]], s.compressForeign ? "on" : "off", (v) => save(v === "on"));
  val.append(from, sizes, seg, sel);
  row.append(who, val);
  return row;
}

// growthPlansRow is the plan types each provider lists (T-362, T-365):
// what its accounts can be set to in the account editor and what the
// shares above by plan type offer. Each provider is a comma-separated
// list; empty follows magpie's own (settings.ProviderPlans), saved at
// once (settings/provider-plans) apart from the policies' draft.
function growthPlansRow(s) {
  const row = el("div", "row pref growth-plans");
  const who = el("div", "who");
  who.append(el("div", "name", t("Plan types by provider")),
    el("div", "sub", t("The plan types each provider offers for its accounts, separate them with commas. They are what an account's plan type can be set to, and what the shares and conversations at once by plan type list. Empty follows magpie's own list.")));
  row.append(who);
  const val = el("div", "val");
  const box = el("div", "growth-plans-box");
  const providers = s.shareProviders || [];
  const redraw = () => row.replaceWith(growthPlansRow(prefs || s));
  for (const p of providers) {
    const line = el("label", "growth-plans-line");
    line.append(el("span", "growth-plans-name", p.name));
    const own = s.providerPlans?.[p.id];
    const i = input(Array.isArray(own) ? own.join(", ") : "", t("Default list"));
    i.className = "words growth-plans-input";
    i.setAttribute("aria-label", t("Plan types for {provider}", { provider: p.name }));
    let sent = i.value;
    i.onchange = () => {
      const v = i.value.trim();
      if (v === sent) return;
      const plans = v === "" ? [] : v.split(",").map((x) => x.trim()).filter((x) => x !== "");
      const was = sent;
      sent = v;
      writingPrefs(api("settings/provider-plans", { provider: p.id, plans }))
        .then((ns) => { prefs = state.settings = ns; status(t("Saved"), "ok", 1500); redraw(); },
          (e) => { if (sent === v) { sent = was; i.value = was; } statusErr(e); });
    };
    line.append(i);
    box.append(line);
  }
  val.append(box);
  row.append(val);
  return row;
}

// growthSharesRow is how many users an account of a provider may be
// bound to by the user's tier (T-243), the gateway bound by user, and by
// the account's plan type too (T-362): a row a provider with its own
// shares, an input a tier, empty to follow user-tiers.json's share (its
// placeholder), each change saved at once (settings/provider-shares) apart
// from the policies' draft. A provider's Plan selector picks All plans,
// the shares every account of it follows, or one plan type, whose accounts
// follow the inputs shown apart from the provider's (empty follows its by
// tier). A provider is added from a menu, and kept off the list again with
// nothing saved of it. With a free tier, a last input a provider's low use
// (T-279): under that daily share of its week an account takes one free
// user more, empty off (settings/provider-low-use).
function growthSharesRow(s) {
  const row = el("div", "row pref growth-shares");
  const who = el("div", "who");
  who.append(el("div", "name", t("Users per account, by provider")),
    el("div", "sub", t("With the gateway bound by user, how many users one account of a provider may be bound to, by each user's tier. Empty follows user-tiers.json (its number shown); 1 is the user's own alone, 0 any number. A provider's Plan picks All plans or one plan type, whose accounts follow shares of their own (empty follows the provider's). Unless you let different tiers share one below, an account is shared by users of one tier only; users of several tiers bound to one before keep it.")));
  row.append(who);
  const tiers = s.shareTiers || [], most = s.shareMost || 1000, lowMost = s.lowUseMost || 100;
  // the tier an account of low use takes one more user of (lowUseTier)
  const free = tiers.some((x) => x.name.toLowerCase() === "free");
  if (!tiers.length) {
    row.append(el("div", "sub err growth-shares-unknown", t("user-tiers.json can't be read, so its tiers aren't known")));
    return row;
  }
  const names = new Map((s.shareProviders || []).map((p) => [p.id, p.name]));
  // the providers shown: those with shares or a low use saved, by tier or
  // by plan, and one just added
  const shown = [...new Set([...Object.keys(s.providerShares || {}), ...Object.keys(s.providerPlanShares || {}), ...(free ? Object.keys(s.providerLowUse || {}) : [])])];
  const added = growthSharesRow.added?.filter((id) => !shown.includes(id) && names.has(id)) || [];
  growthSharesRow.added = added;
  const ids = [...shown, ...added].sort((a, b) => (names.get(a) || a).localeCompare(names.get(b) || b));
  // the plan type each provider's row shows: All plans (""), or one of its
  // plans (T-362). Kept across redraws, as a provider just added is.
  const chosen = growthSharesRow.plan || (growthSharesRow.plan = {});
  const planKey = (p) => p.trim().replace(/\s+/g, " ").toLowerCase();
  const wrap = el("div", "growth-shares-wrap");
  const grid = el("div", "growth-shares-grid");
  grid.style.gridTemplateColumns = `minmax(3.4em, 11em) minmax(3.6em, 6em) repeat(${tiers.length}, minmax(2.8em, 4.5em))${free ? " minmax(2.9em, 5em)" : ""} auto`;
  grid.setAttribute("role", "table");
  grid.setAttribute("aria-label", t("Users per account, by provider"));
  const cell = (cls, text) => { const c = el("div", cls, text); c.setAttribute("role", "cell"); return c; };
  grid.append(cell("gs-head", t("Provider")), cell("gs-head gs-plan-head", t("Plan")), ...tiers.map((x) => { const c = cell("gs-head gs-tier", x.name); c.title = x.aliases?.length ? `${x.name} (${x.aliases.join(", ")})` : x.name; return c; }));
  if (free) { const c = cell("gs-head gs-low-head", t("free +1 under")); c.title = t("free +1 under (% a day)"); grid.append(c); }
  grid.append(cell("gs-head", ""));
  // whether provider id has shares by tier, shares by plan, or a low use,
  // saved, as the settings now say
  const ownShares = (id) => Object.keys((prefs || s).providerShares?.[id] || {}).length > 0;
  const ownPlans = (id) => Object.keys((prefs || s).providerPlanShares?.[id] || {}).length > 0;
  const ownLow = (id) => free && (prefs || s).providerLowUse?.[id] != null;
  const redraw = () => row.replaceWith(growthSharesRow(prefs || s));
  // send is the provider's shares, or its plan's, as its inputs hold them,
  // null with none, each after the one before it of the row (chain): two
  // cells changed in turn never race, the later sent last with both
  const send = (id, inputs, chain, plan = "") => {
    const out = {};
    tiers.forEach((x, i) => { const v = inputs[i].value.trim(); if (v !== "") out[x.name] = +v; });
    const none = !Object.keys(out).length;
    const body = { provider: id, shares: none ? null : out };
    if (plan) body.plan = plan;
    const go = () => writingPrefs(api("settings/provider-shares", body))
      .then((ns) => { prefs = state.settings = ns; gone(id); status(t("Saved"), "ok", 1500); });
    const p = chain.at.then(go, go);
    chain.at = p.catch(() => {});
    return p;
  };
  // gone drops provider id's row once nothing of it is saved
  const gone = (id) => {
    if (ownShares(id) || ownPlans(id) || ownLow(id)) return;
    growthSharesRow.added = (growthSharesRow.added || []).filter((x) => x !== id);
    delete chosen[id];
    redraw();
  };
  // sendLow is the provider's low use as its input holds it, null empty,
  // in the row's turn (chain)
  const sendLow = (id, v, chain) => {
    const go = () => writingPrefs(api("settings/provider-low-use", { provider: id, percent: v === "" ? null : +v }))
      .then((ns) => { prefs = state.settings = ns; gone(id); status(t("Saved"), "ok", 1500); });
    const p = chain.at.then(go, go);
    chain.at = p.catch(() => {});
    return p;
  };
  const lowInputs = new Map();
  for (const id of ids) {
    const base = s.providerShares?.[id] || {};
    const plans = s.sharePlans?.[id] || [];
    const plan = chosen[id] || "";
    const own = plan ? (s.providerPlanShares?.[id]?.[planKey(plan)] || {}) : base;
    const label = names.get(id) || id;
    const chain = { at: Promise.resolve() };
    const name = cell("gs-name", label);
    name.title = names.has(id) ? id : t("{id} is no longer in Providers", { id });
    if (!names.has(id)) name.classList.add("gone");
    grid.append(name);
    // All plans, then each of the provider's plan types, and one an account
    // of it carries that none lists (a custom value)
    // the app's own menu (no native select): All plans, then each of the
    // provider's plan types, and one an account of it carries that none
    // lists (a custom value)
    const listed = [];
    const opts = [{ v: "", name: t("All plans"), note: "", literalName: true }];
    for (const p of plans) {
      if (listed.some((x) => planKey(x) === planKey(p))) continue;
      listed.push(p);
      opts.push({ v: p, name: p, note: "", literalName: true });
    }
    if (plan && !listed.some((x) => planKey(x) === planKey(plan))) opts.push({ v: plan, name: plan, note: "", literalName: true });
    const sel = el("button", "gs-plan");
    sel.type = "button";
    sel.setAttribute("aria-haspopup", "menu");
    sel.setAttribute("aria-expanded", "false");
    sel.setAttribute("aria-label", t("Shares for {provider}: all its accounts, or one plan type", { provider: label }));
    sel.append(el("span", "", plan || t("All plans")));
    sel.onclick = (e) => {
      e.stopPropagation();
      if (sel.classList.contains("open")) return closeProtoMenu();
      openProtoMenu(sel, opts, plan, (v) => { chosen[id] = v; redraw(); }, t("Shares for {provider}: all its accounts, or one plan type", { provider: label }), "sess-menu");
    };
    const planCell = cell("gs-cell gs-plan-cell");
    planCell.append(sel);
    grid.append(planCell);
    const inputs = tiers.map((x) => {
      const v = own[x.name] == null ? "" : String(own[x.name]);
      // a plan's empty input follows the provider's share by tier, shown
      const ph = plan && base[x.name] != null ? String(base[x.name]) : String(x.share);
      const i = input(v, ph, "number");
      i.className = "gs-share";
      i.dataset.tier = x.name;
      i.min = "0";
      i.max = String(most);
      i.step = "1";
      i.setAttribute("aria-label", plan
        ? t("Users per account of {provider}'s {plan} accounts for tier {tier}", { provider: label, plan, tier: x.name })
        : t("Users per account of {provider} for tier {tier}", { provider: label, tier: x.name }));
      let sent = i.value;
      i.onchange = () => {
        const v = i.value.trim();
        // a number field holding words reads as empty: said, not cleared
        if (i.validity.badInput || v !== "" && (!/^\d+$/.test(v) || +v > most)) {
          status(t("An account is shared by 1 to {n} users, or 0 for any number", { n: most }), "err");
          i.value = sent;
          return;
        }
        const was = sent;
        sent = v;
        send(id, inputs, chain, plan).catch((e) => { if (sent === v) { sent = was; i.value = was; } statusErr(e); });
      };
      const c = cell("gs-cell");
      c.append(i);
      grid.append(c);
      return i;
    });
    if (free) {
      const was = s.providerLowUse?.[id];
      const i = input(was == null ? "" : String(was), t("Off"), "number");
      i.className = "gs-low";
      i.min = "1";
      i.max = String(lowMost);
      i.step = "1";
      i.setAttribute("aria-label", t("Free +1 under this share a day of the week, for {provider}", { provider: label }));
      let sent = i.value;
      i.onchange = () => {
        const v = i.value.trim();
        if (i.validity.badInput || v !== "" && (!/^\d+$/.test(v) || +v < 1 || +v > lowMost)) {
          status(t("Free +1 is under 1% to {n}% a day, or empty for off", { n: lowMost }), "err");
          i.value = sent;
          return;
        }
        const back = sent;
        sent = v;
        sendLow(id, v, chain).catch((e) => { if (sent === v) { sent = back; i.value = back; } statusErr(e); });
      };
      lowInputs.set(id, i);
      const c = cell("gs-cell");
      c.append(i);
      grid.append(c);
    }
    const rm = el("button", "text gs-remove", t("Remove"));
    rm.type = "button";
    rm.setAttribute("aria-label", t("Follow user-tiers.json for {provider}", { provider: label }));
    // saved since the row was drawn too (a provider just added): its
    // shares as the settings now say. Removing takes its plans with it.
    rm.onclick = () => {
      const shares = ownShares(id), plans = ownPlans(id), low = ownLow(id), li = lowInputs.get(id);
      if (!shares && !plans && !low) { growthSharesRow.added = (growthSharesRow.added || []).filter((x) => x !== id); delete chosen[id]; return redraw(); }
      const was = inputs.map((i) => i.value), lowWas = li?.value;
      if (shares || plans) {
        inputs.forEach((i) => { i.value = ""; });
        send(id, inputs, chain, "").catch((e) => { inputs.forEach((i, n) => { i.value = was[n]; }); statusErr(e); });
      }
      if (low) {
        li.value = "";
        sendLow(id, "", chain).catch((e) => { li.value = lowWas; statusErr(e); });
      }
    };
    const c = cell("gs-cell");
    c.append(rm);
    grid.append(c);
  }
  if (ids.length) {
    wrap.append(grid);
  }
  if (free) wrap.append(el("div", "sub growth-low-says", t("Free +1: an account whose week is used, on average, less than this share a day (from its second day) takes one free user more than its share, once; a user who goes idle frees the seat, given again only while the use is still low. Empty is off.")));
  const left = [...names].filter(([id]) => !ids.includes(id));
  const add = el("button", "text gs-add", t("Add a provider"));
  add.type = "button";
  add.disabled = !left.length;
  add.setAttribute("aria-haspopup", "menu");
  add.setAttribute("aria-expanded", "false");
  add.onclick = (e) => {
    e.stopPropagation();
    if (add.classList.contains("open")) return closeProtoMenu();
    const opts = left.map(([id, name]) => ({ v: id, name, note: id === name ? "" : id, literalName: true }));
    openProtoMenu(add, opts, "", (id) => {
      growthSharesRow.added = [...(growthSharesRow.added || []), id];
      redraw();
    }, "A provider with shares of its own", "", "left", false, left.length > 8 ? "Find a provider" : "");
  };
  wrap.append(add);
  row.append(wrap);
  return row;
}

// growthMixRow is which providers let users of different tiers share one
// of their accounts (settings.ProviderSharesMixTiers, T-362), a switch
// each, saved at once (settings/provider-shares-mix-tiers): off, as by
// default, an account of the provider is shared by users of one tier
// only, as it always was.
function growthMixRow(s) {
  const row = el("div", "row pref growth-mix");
  const who = el("div", "who");
  who.append(el("div", "name", t("Users of different tiers on one account")),
    el("div", "sub", t("On, users of different tiers (free, plus…) may be bound to one account of a provider, each tier's share still holding; off, as by default, an account is shared by users of one tier only, as it always was. Users of several tiers bound to one before keep it.")));
  const val = el("div", "val");
  const box = el("div", "growth-plans-box growth-mix-box");
  const mix = s.providerSharesMixTiers || {};
  const on = (id) => (id in mix ? !!mix[id] : !!mix["*"]);
  const redraw = () => row.replaceWith(growthMixRow(prefs || s));
  for (const p of s.shareProviders || []) {
    const line = el("label", "growth-plans-line growth-mix-line");
    line.append(el("span", "growth-plans-name", p.name));
    const save = (want) => {
      if (want === on(p.id)) return;
      writingPrefs(api("settings/provider-shares-mix-tiers", { provider: p.id, on: want }))
        .then((ns) => { prefs = state.settings = ns; redraw(); status(t("Saved"), "ok", 1500); },
          (e) => { statusErr(e); redraw(); });
    };
    const ctl = segs([["off", t("Off")], ["on", t("On")]], on(p.id) ? "on" : "off", (v) => save(v === "on"));
    ctl.setAttribute("aria-label", t("Users of different tiers on {provider}'s accounts", { provider: p.name }));
    line.append(ctl);
    box.append(line);
  }
  val.append(box);
  row.append(who, val);
  return row;
}

// growthEditor is the policy p's name, kind and numbers, read only for
// magpie's own, with Make default, Copy and Delete
function growthEditor(p, d, all, edit, redraw) {
  const ed = el("div", "gp-edit");
  const top = el("div", "gp-line");
  if (p.builtin) {
    top.append(el("span", "gp-title", growthName(p)));
  } else {
    const name = input(p.name, t("Name"));
    name.className = "words growth-name";
    name.setAttribute("aria-label", t("Name"));
    name.maxLength = 64;
    name.oninput = () => {
      p.name = name.value;
      const shown = ed.closest(".gp")?.querySelector(`.gp-item[data-id="${CSS.escape(p.id)}"] .gp-name`);
      if (shown) shown.textContent = p.name;
      edit();
    };
    top.append(name);
  }
  const acts = el("span", "gp-acts");
  if (p.id !== d.def) {
    const def = el("button", "text growth-make-default", t("Make default"));
    def.type = "button";
    def.onclick = () => { d.def = p.id; edit(); redraw(); };
    acts.append(def);
  }
  if (p.kind !== "off") {
    const copy = el("button", "text growth-copy", t("Copy"));
    copy.type = "button";
    copy.onclick = () => {
      const c = growthEditable(p);
      c.id = growthFreeID(all);
      c.name = growthFreeName(all, t("Copy of {name}", { name: growthName(p) }));
      d.own.push(c);
      growthSel = c.id;
      edit();
      redraw();
    };
    acts.append(copy);
  }
  if (!p.builtin) {
    const del = el("button", "text growth-delete", t("Delete"));
    del.type = "button";
    if (p.id === d.def) {
      del.disabled = true;
      del.dataset.def = "1";
      del.title = t("Make another policy the default first");
    } else if (growthChart.usesOf.has(p.id)) growthDelHeld(del, growthChart.usesOf.get(p.id));
    del.onclick = () => { d.own = d.own.filter((x) => x !== p); growthSel = d.def; edit(); redraw(); };
    acts.append(del);
  }
  top.append(acts);
  ed.append(top);

  if (p.builtin) {
    ed.append(el("div", "gp-note", p.kind === "off" ? t("magpie's own policy: no account is held.") : t("magpie's own policy, read only. Copy it to change it.")));
    if (p.kind !== "off") ed.append(growthCountNote(p));
    return ed;
  }
  const kind = segs([["ramp", t("Ramp")], ["stages", t("In stages")]], p.kind, (v) => {
    p.kind = v;
    if (v === "ramp" && !p.start) [p.start, p.days] = ["50", "14"];
    if (v === "stages" && !p.stages.length) p.stages.push({ from: "0", window: "5h", cap: p.start || "50" });
    edit();
    redraw();
  });
  kind.setAttribute("aria-label", t("How it grows"));
  ed.append(kind);
  ed.append(...growthCountLine(p, edit, redraw));
  ed.append(...growthSessionsLine(p, edit));

  if (p.kind === "ramp") {
    const line = el("div", "gp-line gp-ramp");
    const start = input(p.start, "50");
    start.className = "words growth-start";
    start.inputMode = "numeric";
    start.setAttribute("aria-label", t("Share on day 0, in percent"));
    start.oninput = () => { p.start = start.value.trim(); edit(); };
    const days = input(p.days, "14");
    days.className = "words growth-days";
    days.inputMode = "numeric";
    days.setAttribute("aria-label", t("Days to reach 100%"));
    days.oninput = () => { p.days = days.value.trim(); edit(); };
    // the days field sits where its language says the number, in a phrase
    // of the plugin's own: the core's "days" is a weekday picker's 星期
    // (T-147)
    const [before, after = ""] = t("reaches 100% in {days} days").split("{days}");
    line.append(el("span", "gp-lab", t("Starts at")), start, el("span", "growth-pct", "%"));
    if (before.trim()) line.append(el("span", "gp-lab", before.trim()));
    line.append(days);
    if (after.trim()) line.append(el("span", "gp-lab", after.trim()));
    ed.append(line, el("div", "gp-note", t("Every window, the 5 hours and the week alike, is held at this share on day 0, rising each day to 100% on the last.")));
    return ed;
  }

  // a stage's days, as the starts typed say them: its window's share lasts
  // until the next stage that holds the same window (T-128)
  const startsOf = (win) => p.stages.filter((g) => g.window === win).map((g) => Number(g.from)).filter((n) => Number.isInteger(n) && n >= 0).sort((a, b) => a - b);
  const daysOf = (from, win) => {
    const next = startsOf(win).find((n) => n > from);
    return next === undefined ? t("From day {from} on", { from }) : t("Days {from} to {to}", { from, to: next });
  };
  p.stages.forEach((g, i) => {
    const r = el("div", "gp-line growth-stage");
    r.append(el("span", "gp-days", Number.isInteger(Number(g.from)) && g.from !== "" ? daysOf(Number(g.from), g.window) : t("A stage with no start day")));
    const from = input(g.from, "0");
    from.className = "words growth-from";
    from.inputMode = "numeric";
    from.setAttribute("aria-label", t("Starts on day"));
    from.oninput = () => { g.from = from.value.trim(); edit(); };
    from.onchange = redraw;
    const win = segs(GROWTH_WINDOWS.map(([id, name]) => [id, t(name)]), g.window, (v) => { g.window = v; edit(); redraw(); });
    win.setAttribute("aria-label", t("Window held"));
    const cap = input(g.cap, "80");
    cap.className = "words growth-cap";
    cap.inputMode = "numeric";
    cap.setAttribute("aria-label", t("Share of the window, in percent"));
    cap.oninput = () => { g.cap = cap.value.trim(); edit(); };
    const del = el("button", "text growth-del", "×");
    del.type = "button";
    del.title = t("Remove this stage");
    del.setAttribute("aria-label", del.title);
    del.onclick = () => { p.stages.splice(i, 1); edit(); redraw(); };
    r.append(from, win, cap, el("span", "growth-pct", "%"), del);
    ed.append(r);
  });
  const add = el("button", "text growth-add", t("Add a stage"));
  add.type = "button";
  add.onclick = () => {
    const last = Math.max(-1, ...p.stages.map((g) => Number(g.from)).filter(Number.isInteger));
    p.stages.push({ from: String(last + 1), window: "5h", cap: "90" });
    edit();
    redraw();
    [...ed.querySelectorAll(".growth-stage")].at(-1)?.querySelector(".growth-from")?.focus(NO_SCROLL);
  };
  // stages saved before T-128 read differently now (T-136)
  ed.append(add, el("div", "gp-note growth-stages-note", t("Each window keeps the share of the latest stage that lists it: a stage that leaves a window out leaves it as it was. magpie used to let such a window go.")));
  return ed;
}

// growthCountLine is how the policy p counts an account's days (T-134):
// every day since its first use, or only the days the gateway served a
// request of it, with what that means for an account the gateway doesn't
// serve
function growthCountLine(p, edit, redraw) {
  const line = el("div", "gp-line growth-count");
  const pick = segs([["", t("Calendar days")], ["used", t("Days used")]], p.countDays || "", (v) => { p.countDays = v; edit(); redraw(); });
  pick.setAttribute("aria-label", t("How its days are counted"));
  line.append(el("span", "gp-lab", t("Days counted")), pick);
  return [line, growthCountNote(p)];
}

// growthPlanTypes are the plan types the providers list (state.sharePlans,
// T-362), each provider's apart (T-377: Claude's pro and Codex's pro have
// limits of their own), then any a saved policy names that none lists now
// (an account's custom value, or a key written before T-377 for a plan
// alone), as [{key, name}]. A provider's key is "provider/plan"; one with
// no provider (a key written before T-377) keeps its plan as key.
function growthPlanTypes(named = {}) {
  const s = prefs || state.settings || {};
  const out = [], seen = new Set();
  const add = (key, name) => {
    if (!key || seen.has(key)) return;
    seen.add(key);
    out.push({ key, name });
  };
  for (const p of s.shareProviders || []) for (const plan of s.sharePlans?.[p.id] || []) {
    const k = growthPlanKey(plan);
    add(`${p.id}/${k}`, `${p.name} · ${plan}`);
  }
  for (const plan of Object.keys(named || {})) {
    const key = growthPlanKey(plan);
    const name = String(plan).trim().replace(/\s+/g, " ");
    add(key, key.includes("/") ? name : t("{plan} (any provider)", { plan: name }));
  }
  return out;
}

// growthSessionsLine is the most conversations the policy p holds one
// account to at once (T-335): empty for none, as before it; and by plan
// type (T-366), an input a plan type, empty to follow the policy's number.
function growthSessionsLine(p, edit) {
  const line = el("div", "gp-line growth-sessions");
  const n = input(p.sessions ?? "", "");
  n.className = "words growth-sessions-n";
  n.inputMode = "numeric";
  n.setAttribute("aria-label", t("Conversations at once, or empty for none"));
  n.oninput = () => { p.sessions = n.value.trim(); edit(); };
  line.append(el("span", "gp-lab", t("Conversations at once")), n);
  const plans = growthPlanTypes(p.sessionsByPlan);
  const by = el("div", "gp-plan-caps");
  if (plans.length) {
    by.append(el("span", "gp-lab", t("By plan type")));
    for (const plan of plans) {
      const row = el("label", "gp-plan-cap");
      row.append(el("span", "gp-plan-name", plan.name));
      const c = input(String(p.sessionsByPlan?.[plan.key] ?? ""), "");
      c.className = "words growth-sessions-plan";
      c.inputMode = "numeric";
      c.dataset.plan = plan.key;
      c.setAttribute("aria-label", t("Conversations at once on {plan}, or empty to follow the policy's", { plan: plan.name }));
      c.oninput = () => {
        p.sessionsByPlan = p.sessionsByPlan || {};
        const v = c.value.trim();
        if (v === "") delete p.sessionsByPlan[plan.key];
        else p.sessionsByPlan[plan.key] = v;
        edit();
      };
      row.append(c);
      by.append(row);
    }
  }
  return [line, el("div", "gp-note growth-sessions-note", t("At most this many conversations run on one account at once: a new one starts on another of your accounts under its own limit, and when every account is at its limit it is refused (429), never started over it. One already under way keeps its account, and a tool call within a turn never moves. Empty leaves each account uncapped, as before; it holds only while the policy still holds the account's windows, so an account done ramping takes conversations as any other (the hard limit below still holds it).")), ...(plans.length ? [by, el("div", "gp-note growth-sessions-plan-note", t("By plan type, an account of a plan with a limit of its own is held to that number instead, and one of a plan type listed nowhere follows the number above."))] : [])];
}

// growthCountNote says what p's way of counting days means; a built-in
// ramp's too, which counts the days used (需求方 2026-11-11)
const growthCountNote = (p) => el("div", "gp-note growth-count-note", p.countDays === "used"
  ? t("Only a day the gateway served a request of the account counts, so an idle account stays on its day. An account magpie doesn't send requests for (Claude Code kept to the agent, Codex switch-only) counts calendar days.")
  : t("Every day since its first use counts, used or not."));

// growthAsk asks for the chart of p as the page has it, once its numbers
// are a policy; until then, and while it is asked, the last chart stays,
// faded
function growthAsk(p) {
  const [out] = growthOut(p);
  const key = out ? JSON.stringify({ id: out.id, kind: out.kind, start: out.start, days: out.days, stages: out.stages, countDays: out.countDays }) : "";
  growthChart.want = key;
  growthChart.err = "";
  growthChart.policy = p;
  clearTimeout(growthChart.timer);
  if (key && key === growthChart.key) return growthDraw();
  growthDraw();
  if (!key) return;
  growthChart.timer = setTimeout(() => {
    // only the last ask's answer is drawn: one asked with the same key
    // before a pick was cleared, and back after, says the pick is still
    // there (T-145)
    const asked = ++growthChart.asked;
    api("growth/preview", { policy: out }).then((data) => {
      if (growthChart.want !== key || growthChart.asked !== asked) return;
      growthChart.key = key;
      growthChart.data = data;
      if (data?.uses) growthChart.usesOf.set(out.id, data.uses);
      growthChart.err = "";
      growthDraw();
    }).catch((e) => {
      if (growthChart.want !== key || growthChart.asked !== asked) return;
      growthChart.err = t("magpie couldn't draw this policy: {why}", { why: growthWhy(e) });
      growthDraw();
    });
  }, growthChart.data ? 120 : 0);
}

const gsvg = (tag, attrs = {}) => {
  const e = document.createElementNS(GROWTH_SVG, tag);
  for (const [k, v] of Object.entries(attrs)) e.setAttribute(k, v);
  return e;
};

// growthDraw draws the last chart that came back into its box: a line a
// window, a step a day, and each account a dot on its day
function growthDraw() {
  const box = growthChart.box;
  if (!box) return;
  const data = growthChart.data;
  // a redraw (a resize, the answer coming in) keeps the day a reader is on
  const had = box.contains(document.activeElement) ? growthChart.day : -1;
  box.classList.toggle("stale", growthChart.key !== growthChart.want || !data);
  box.replaceChildren();
  const pts = data?.points || [];
  const W = Math.max(240, box.clientWidth || 480), H = 180, L = 38, R = 12, T = 10, B = 24;
  const last = Math.max(1, pts.length - 1);
  const x = (day) => L + ((W - L - R) * Math.min(day, last)) / last;
  const y = (v) => T + ((H - T - B) * (100 - v)) / 100;
  const chart = gsvg("svg", { width: W, height: H, viewBox: `0 0 ${W} ${H}`, class: "gp-svg", tabindex: "0", role: "group" });
  chart.setAttribute("aria-label", t("Each day's share of the 5 hours and the week"));
  for (const v of [0, 25, 50, 75, 100]) {
    chart.append(gsvg("line", { x1: L, x2: W - R, y1: y(v), y2: y(v), class: v ? "grid" : "base" }));
    const lab = gsvg("text", { x: L - 6, y: y(v) + 3.5, class: "tick", "text-anchor": "end" });
    lab.textContent = `${v}%`;
    chart.append(lab);
  }
  const step = Math.max(1, Math.ceil(last / Math.max(2, Math.floor((W - L - R) / 56))));
  for (let day = 0; day <= last; day += step) {
    if (day && last - day < step / 2 && day !== last) continue;
    const lab = gsvg("text", { x: x(day), y: H - 7, class: "tick", "text-anchor": day ? "middle" : "start" });
    lab.textContent = String(day);
    chart.append(lab);
  }
  if (last % step) {
    const lab = gsvg("text", { x: x(last), y: H - 7, class: "tick", "text-anchor": "end" });
    lab.textContent = String(last);
    chart.append(lab);
  }
  for (const [k, cls] of [["fiveHours", "five"], ["week", "week"]]) {
    if (!pts.length) break;
    let path = `M${x(0)} ${y(pts[0][k])}`;
    for (let i = 1; i < pts.length; i++) path += `H${x(pts[i].day)}V${y(pts[i][k])}`;
    chart.append(gsvg("path", { d: path, class: "ln " + cls, "data-window": cls }));
  }
  // the accounts on each day: past the last day drawn, on its edge
  const byDay = new Map();
  for (const a of data?.accounts || []) {
    const day = Math.min(a.day, last);
    if (!byDay.has(day)) byDay.set(day, []);
    byDay.get(day).push(a);
  }
  const at = (day) => pts[Math.min(day, pts.length - 1)];
  for (const [day, as] of byDay) {
    if (!at(day)) continue;
    chart.append(gsvg("circle", { cx: x(day), cy: y(Math.min(at(day).fiveHours, at(day).week)), r: as.length > 1 ? 5.5 : 4.5, class: "acct", "data-day": day }));
  }
  const hair = gsvg("line", { y1: T, y2: H - B, class: "hair" });
  hair.style.display = "none";
  chart.append(hair);
  const tip = el("div", "gp-tip");
  tip.hidden = true;
  let shown = -1;
  const show = (day) => {
    if (!pts.length) return;
    day = Math.max(0, Math.min(last, day));
    shown = day;
    growthChart.day = day;
    const p = at(day);
    hair.setAttribute("x1", x(day));
    hair.setAttribute("x2", x(day));
    hair.style.display = "";
    tip.replaceChildren(el("b", "", t("Day {day}", { day })));
    for (const [k, cls, name] of [["fiveHours", "five", "5 hours"], ["week", "week", "7 days"]]) {
      const r = el("div", "gp-tip-row");
      r.append(el("i", "gp-key " + cls), el("span", "", t(name)), el("em", "", `${p[k]}%`));
      tip.append(r);
    }
    for (const a of byDay.get(day) || []) {
      const r = el("div", "gp-tip-acct");
      r.append(el("span", "", a.account), el("em", "", a.waiting ? t("not used yet") : t("now on day {day}", { day: a.day })));
      r.title = a.name;
      tip.append(r);
    }
    tip.hidden = false;
    const left = x(day) + 12;
    tip.style.left = "";
    tip.style.right = "";
    if (left + 200 > W) tip.style.right = `${W - x(day) + 12}px`;
    else tip.style.left = `${left}px`;
  };
  const hide = () => { shown = -1; tip.hidden = true; hair.style.display = "none"; };
  chart.addEventListener("pointermove", (e) => {
    const r = chart.getBoundingClientRect();
    show(Math.round(((e.clientX - r.left - L) / (W - L - R)) * last));
  });
  chart.addEventListener("pointerleave", () => { if (document.activeElement !== chart) hide(); });
  chart.addEventListener("focus", () => show(0));
  chart.addEventListener("blur", hide);
  chart.addEventListener("keydown", (e) => {
    const go = { ArrowRight: 1, ArrowLeft: -1, End: last, Home: -last }[e.key];
    if (go === undefined) return;
    e.preventDefault();
    show((shown < 0 ? 0 : shown) + go);
  });
  box.append(chart, tip);
  if (growthChart.err && growthChart.key !== growthChart.want) box.append(el("div", "gp-note err growth-chart-err", growthChart.err));
  if (had >= 0) { chart.focus(NO_SCROLL); show(had); }
  growthTableFill();
  growthUseFill();
}

// growthUseFill says which subscriptions the policy shown holds, how
// many of their accounts picked it themselves (T-133) and how many ramp
// up now; a policy a subscription or an account picked can't be deleted
// until it is picked no more (T-131), as the server refuses too. A pick
// that holds nothing is listed as the server counts it (T-145): of a
// subscription turned off, of one Providers has no row of, of an account
// its subscription no longer lists, and of a provider of keys whose
// record kept one (T-152); all but the first have no other place to be
// changed, so each is cleared here.
function growthUseFill() {
  const box = growthChart.box?.closest("#growthList"), say = box?.querySelector(".growth-uses");
  if (!say) return;
  const uses = growthChart.key === growthChart.want ? growthChart.data?.uses : null;
  if (!uses) return say.replaceChildren();
  const line = (u) => {
    const own = u.accountsPicked ? t(u.accountsPicked === 1 ? "1 account picked it" : "{n} accounts picked it", { n: u.accountsPicked }) : "";
    const name = u.off ? t("{name} (turned off)", { name: u.name }) : u.unlisted ? t("{name} (not in Providers)", { name: u.name })
      : u.keyed ? t("{name} (keys, no accounts)", { name: u.name }) : u.name;
    if (u.off || u.unlisted || u.keyed) {
      // it holds no account now: nothing ramps up
      if (!u.picked) return t("{name}: {own}", { name, own });
      const said = t("{name} picked it", { name });
      return own ? said + " · " + own : said;
    }
    if (u.accountsOnly) return t("{name}: {own} · {n} ramping up", { name, own, n: u.accounts });
    const said = t(u.picked ? "{name} picked it · {n} ramping up" : "{name} follows the default · {n} ramping up", { name, n: u.accounts });
    return own ? said + " · " + own : said;
  };
  // clearing a pick asks for the chart again, whose In use then leaves it
  // out; one the server refuses says why
  const clear = (b, path, body) => {
    b.disabled = true;
    api(path, { ...body, growthPolicy: "" }).then(() => {
      growthChart.key = "";
      if (growthChart.policy) growthAsk(growthChart.policy);
    }, (e) => { b.disabled = false; status(growthWhy(e), "err"); });
  };
  const clearer = (path, body) => {
    const b = el("button", "text growth-clear", t("Clear the pick"));
    b.type = "button";
    b.onclick = () => clear(b, path, body);
    return b;
  };
  const rows = [];
  for (const u of uses) {
    const row = el("div", "growth-use", line(u));
    if ((u.unlisted || u.keyed) && u.picked) row.append(" ", clearer("provider/growthpolicy", { id: u.provider }));
    rows.push(row);
    for (const a of u.gone || []) {
      const g = el("div", "growth-use growth-gone-pick", t(u.keyed ? "{account} picked it, but {name} has keys, not accounts" : "{account} picked it, but {name} no longer lists it", { account: a, name: u.name }));
      g.append(" ", clearer("provider/accountgrowthpolicy", { id: u.provider, account: a }));
      rows.push(g);
    }
  }
  say.replaceChildren(...(rows.length ? rows : [el("div", "growth-use", t("No subscription is held by it"))]));
  const del = box.querySelector(".growth-delete");
  if (del) growthDelHeld(del, uses);
}

// growthDelHeld turns Delete off while uses says a subscription or an
// account picked the policy, with what to change first: as the editor
// builds it, from the last In use of the same policy, and again as each
// one comes back (T-144); on again once nothing picks it, as after Clear
// the pick. The default's stays off whatever picks it.
function growthDelHeld(del, uses) {
  if (del.dataset.def) return;
  const picked = uses.filter((u) => u.picked || u.accountsPicked).map((u) => u.name);
  if (!picked.length) {
    if (del.dataset.held) { delete del.dataset.held; del.disabled = false; del.removeAttribute("title"); }
    return;
  }
  del.disabled = true;
  del.dataset.held = "1";
  del.title = uses.some((u) => u.unlisted || u.keyed || u.gone?.length)
    ? t("{names} picked it: clear what is left here, or pick another policy in its editor or on its accounts' rows, first", { names: picked.join(", ") })
    : uses.some((u) => u.accountsPicked)
      ? t("{names} picked it: pick another policy in its editor or on its accounts' rows first", { names: picked.join(", ") })
      : t("{names} picked it: pick another policy in its editor first", { names: picked.join(", ") });
}

function growthLegend() {
  const lg = el("div", "gp-legend");
  for (const [cls, name] of [["five", "5 hours"], ["week", "7 days"]]) {
    const k = el("span", "gp-leg");
    k.append(el("i", "gp-key " + cls), el("span", "", t(name)));
    lg.append(k);
  }
  const a = el("span", "gp-leg");
  a.append(el("i", "gp-dot"), el("span", "", t("An account, on its day")));
  lg.append(a);
  return lg;
}

// the chart's days as a table, each day a share changes and each day an
// account is on, for a reader who doesn't hover
function growthTable() {
  const det = el("details", "gp-table");
  det.append(el("summary", "", t("Days as a table")));
  det.ontoggle = growthTableFill;
  return det;
}

function growthTableFill() {
  const det = growthChart.box?.parentElement?.querySelector(".gp-table");
  if (!det?.open) return;
  const pts = growthChart.data?.points || [], accts = growthChart.data?.accounts || [];
  const tbl = el("table");
  const hr = el("tr");
  for (const h of [t("Day of use"), t("5 hours"), t("7 days"), t("Accounts")]) hr.append(el("th", "", h));
  tbl.append(hr);
  const lastDay = pts.length - 1;
  pts.forEach((p, i) => {
    const on = accts.filter((a) => Math.min(a.day, lastDay) === p.day);
    const prev = pts[i - 1];
    if (i && i !== lastDay && !on.length && prev.fiveHours === p.fiveHours && prev.week === p.week) return;
    const r = el("tr");
    r.append(el("td", "", String(p.day)), el("td", "", `${p.fiveHours}%`), el("td", "", `${p.week}%`), el("td", "", on.map((a) => a.account).join(", ")));
    tbl.append(r);
  });
  det.querySelector("table")?.remove();
  det.append(tbl);
}
