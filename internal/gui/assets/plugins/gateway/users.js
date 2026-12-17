// The Gateway page's User bindings (plugins/gateway): each provider's
// accounts with how many of the caller's users the gateway keeps on them
// and whether each is out, and the users with their first account and
// spares, as /api/gateway/users reads user-accounts.json: a user bound
// under several gateway keys of one group (the keys that share their
// users and none; any other key alone, T-089) is one row, as the gateway
// counts it one user, with each key named and its accounts each once. Users a service
// names in X-Magpie-User (or the header MAGPIE_USER_HEADER names) are
// bound only while the gateway binds by user (--bind=user); bound by
// session, the bindings are shown as they are and nothing is bound by
// them. Bound by user, each of a user's accounts has an Unbind, confirmed
// first, that lets go of it (/api/gateway/users/unbind) under every key
// of its row the user is bound under, as the gateway binds it one user (T-075): its
// spare is its first then, and a user left with none is bound afresh on
// its next request; bound by session nothing is changed here. A user is moved in
// the file, which the gateway reads again when it changes. Bound by user
// the section shows
// even with nobody bound yet, saying so; bound by session it stays hidden
// while nobody is.
//
// Classic script, loaded before client.js and app.js: nothing here runs
// as it loads.

let userBinds = null;    // what /api/gateway/users said last, or {error}
let userAccounts = [];   // the accounts, from the last read without a search (one with leaves them out)
let userBindMode = null; // {mode, tiers}, from the same read
let userQuery = "";      // the words typed
let userShownFor = "";   // the words userBinds' users were narrowed by
let userBindsRead = 0;   // a newer read wins over an older one still out
let userFindTimer = 0;

async function loadUserBinds() {
  clearTimeout(userFindTimer);
  const read = ++userBindsRead;
  const q = userQuery.trim();
  let out;
  // today's use is the reader's day, in the zone the Usage page reads in
  const zone = typeof usageZone === "function" ? usageZone() : "";
  const qs = new URLSearchParams();
  if (q) qs.set("q", q);
  if (zone) qs.set("tz", zone);
  // its text, not URLSearchParams' size, which WebKit before Safari 17 hasn't (review H1)
  const qt = qs.toString();
  try { out = await api("gateway/users" + (qt ? "?" + qt : "")); } catch (e) {
    out = { error: e.why ? t("user-accounts.json can't be read: {why}", { why: e.why }) : e.message };
  }
  if (read !== userBindsRead) return;
  userBinds = out || { total: 0 };
  userShownFor = q;
  if (out?.accounts) {
    userAccounts = out.accounts;
    userBindMode = { mode: out.mode || "", tiers: out.tiers || null, idleHours: out.idleHours || 0, providerShares: out.providerShares || [], planShares: out.planShares || [], sharesUnknown: !!out.sharesUnknown, oneTier: !!out.oneTier };
  }
  renderUserBinds();
}

// a gateway key a user came with (one of its keys), as the page names it
function userKeyLabel(k) {
  if (!k.key) return t("without a gateway key");
  if (k.keyName) return k.keyName;
  return k.keyGone ? t("a removed gateway key") : t("gateway key {id}", { id: k.key.slice(0, 8) });
}

// what an account's row says under its name
function userAccountSays(a) {
  if (a.providerGone) return `${a.providerName} · ${t("no longer in magpie: its users aren't served")}`;
  if (a.gone) return `${a.providerName} · ${t("no longer on its provider: its users are bound afresh on their next request")}`;
  return `${a.providerName} · ${userSeatState(a)}`;
}

// why an account rests, as the gateway names it
const USER_OUT = { quota: "quota used up", credit: "out of credit", rate: "rate limited", cap: "at its usage cap", auth: "sign-in required", verify: "needs verification", refused: "refused (safety filter)", proxy: "proxy not reachable", restricted: "restricted by the vendor" };

// whether an account can answer now: out, and until when, or unknown when
// the magpie serving the gateway didn't say, never "can answer" then. a
// is undefined for one the page hasn't the accounts of.
function userSeatState(a) {
  if (a?.gone) return t("no longer on its provider");
  // a time passed while the page kept the accounts (a search): not
  // known again until they are read
  if (!a?.outKnown || (a.outUntil && new Date(a.outUntil) <= Date.now())) return t("status unknown");
  if (!a.out) return t("can answer");
  let why = t(USER_OUT[a.out] || "failed");
  if (a.outModel) why = t("{why} for {model}", { why, model: a.outModel });
  return a.outUntil ? t("out · {why} · back {in}", { why, in: untilText(new Date(a.outUntil)) }) : t("out · {why}", { why });
}

// the account of a provider a user's seat names, as the accounts list has it
const userAccountOf = (p, seat) => userAccounts.find((a) => a.provider === p && a.seat === seat);

// one of a user's accounts: its name, first or spare, as the gateway
// reads them (u.seat its first), and its state; bound by user, with an
// Unbind beside it that lets go of it under every key the user is bound
// under
function userSeatChip(u, account, seat) {
  const a = userAccountOf(u.provider, seat);
  const first = seat === u.seat;
  const chip = el("span", "user-seat " + (first ? "first" : "spare") + (!a?.outKnown || a.out || a.gone ? " out" : ""));
  chip.append(el("span", "name", account), el("span", "", ` (${t(first ? "first" : "spare")} · ${userSeatState(a)})`));
  if (userBindMode?.mode !== "user") return chip;
  const held = el("span", "user-seat-held");
  held.append(chip);
  const go = el("button", "text user-unbind", t("Unbind"));
  go.type = "button";
  go.title = t("Lets go of this account for this user");
  go.onclick = () => unbindUserSeat(u, account, seat, go);
  held.append(go);
  return held;
}

// what letting go of one of u's accounts leaves it: a spare, its first
// as it is; its first, the next its first; its only one, bound afresh
function unbindSays(u, seat) {
  if (seat !== u.seat) return t("Its first account stays its first, and its other spares stay.");
  if (u.spares?.length) return t("Its other accounts stay, the next one its first, and take its requests.");
  return t("It is the user's only account of {provider}: its next request binds it afresh.", { provider: u.providerName });
}

// one of u's accounts let go of, once confirmed, under every key u is
// bound under, said so when it has several; the list read again after
async function unbindUserSeat(u, account, seat, go) {
  const says = unbindSays(u, seat);
  if (!await confirmAction(t("Unbind {account} from {user}?", { account, user: u.user }), u.keys.length > 1 ? t("Under each of its gateway keys: {says}", { says }) : says, t("Unbind"))) return;
  go.classList.add("busy");
  let out;
  try {
    out = await api("gateway/users/unbind", { key: u.key || "", provider: u.provider, user: u.user, seat });
  } catch (e) {
    status(e.why ? t("user-accounts.json can't be changed: {why}", { why: e.why }) : e.message, "err");
    return;
  } finally {
    go.classList.remove("busy");
  }
  status(t(out?.unbound ? "{user} let go of {account}" : "{user} was let go of {account} already", { user: u.user, account }), "ok");
  loadUserBinds();
}

// how many users an account a user of tier x is on may be bound to; a
// share left out (a magpie before shares) is 0 as well: no limit, as it
// binds
function userShareSays(x) {
  if (!x.share) return t("shared by any number");
  if (x.share === 1) return t("each its own alone");
  return t("each shared by up to {n}", { n: x.share });
}

// how the gateway binds, said over the lists: bound by user, each tier
// of user-tiers.json with the most accounts it gives and how many users
// share one, the default marked, and when a seat is let go, as the
// magpie serving says (an older one lets nobody go, and doesn't say);
// bound by session, nothing is bound by them, and they are kept as they
// are
function userModeSays(m) {
  if (m?.mode === "session") return t("Binding by user is off (start option --bind=user). The bindings below are kept as they are, and used again once it is on.");
  if (m?.mode !== "user") return "";
  const tiers = m.tiers?.tiers || [];
  let says;
  if (!tiers.length) says = t("Bound by user; the tiers in user-tiers.json are unknown.");
  else {
    // a tier with the other words a caller may send for it: "max (4)"
    const named = (x) => {
      const as = Object.entries(m.tiers.aliases || {}).filter(([, n]) => n === x.name).map(([a]) => a).sort();
      return as.length ? `${x.name} (${as.join(", ")})` : x.name;
    };
    const each = tiers.map((x) => t(x.name === m.tiers.default ? "{tier} up to {n}, {share} (default)" : "{tier} up to {n}, {share}", { tier: named(x), n: x.max_accounts, share: userShareSays(x) }));
    says = t("Bound by user: accounts of each provider each user may have, by its tier: {tiers}.", { tiers: each.join(" · ") });
    // a provider with shares of its own (Settings › Growth policy,
    // T-243): each tier it names, in the tiers' order, in place of the
    // file's share there
    for (const p of m.providerShares || []) {
      const own = tiers.filter((x) => Object.hasOwn(p.shares || {}, x.name)).map((x) => t("{label}: {value}", { label: x.name, value: userShareSays({ share: p.shares[x.name] }) }));
      if (own.length) says += " " + t("{provider}, from Settings › Growth policy: {tiers}.", { provider: p.providerName || p.provider, tiers: own.join(" · ") });
    }
    // shares by the account's plan type (Settings › Growth policy,
    // T-362, T-364): each plan it sets, its tiers' shares in place of the
    // provider's
    for (const p of m.planShares || []) {
      const plans = [];
      for (const [plan, share] of Object.entries(p.plans || {})) {
        const own = tiers.filter((x) => Object.hasOwn(share || {}, x.name)).map((x) => t("{label}: {value}", { label: x.name, value: userShareSays({ share: share[x.name] }) }));
        if (own.length) plans.push(t("{plan}: {shares}", { plan, shares: own.join(" · ") }));
      }
      if (plans.length) says += " " + t("{provider}, from Settings › Growth policy, by plan type: {plans}.", { provider: p.providerName || p.provider, plans: plans.join(" · ") });
    }
    if (m.sharesUnknown) says += " " + t("Settings' users per account by provider can't be read, so a provider may hold to other shares than these.");
  }
  // an account is shared by users of one tier alone (T-243); a magpie
  // before that doesn't say
  if (m.oneTier) says += " " + t("An account is shared only by users of one tier.");
  if (m.idleHours > 0) {
    const days = m.idleHours / 24;
    says += " " + (Number.isInteger(days)
      ? t("A user that sends a provider nothing for {n} days lets go of its accounts there.", { n: days })
      : t("A user that sends a provider nothing for {n} hours lets go of its accounts there.", { n: m.idleHours }));
  }
  return says;
}

// a user's tier under a key (one of its keys): the one its last request
// there named, the default for one bound before tiers; "" while the tiers
// aren't known
const userTierOf = (k) => k.tier || userBindMode?.tiers?.default || "";

// userToday: what a user sent its provider today under its row's keys,
// or (account) what the gateway sent through an account today, whoever
// asked — the cost, the requests and tokens — "—" when nothing
function userToday(u, account) {
  const d = u.today;
  const box = el("div", "user-today" + (d ? "" : " idle"));
  box.append(el("span", "user-today-k", t("Today")));
  if (!d) {
    box.append(el("b", "", "—"));
    box.title = t("Nothing sent today");
    return box;
  }
  // calls with no known price only are no $0 (#3406): "—" (review M1)
  box.append(el("b", "", fmtCost(d) || (d.unpriced ? "—" : fmtCost({ cost: 0, unpriced: 0 }))), el("span", "user-today-n", t("{n} req · {tok} tok", { n: fmtN(d.calls), tok: fmtN(d.tokens) })));
  box.title = t(account ? "Today, through this account: {n} requests, {tok} tokens" : "Today, under its own gateway keys: {n} requests, {tok} tokens", { n: fmtN(d.calls), tok: fmtN(d.tokens) });
  return box;
}

// how many of an account's users its row names; the rest are counted
const USER_BOUND_SHOWN = 8;

// userBoundList: the users bound to an account (需求方 2026-11-13), the
// earliest bound first, each its id and the date it was bound to the
// account, how long ago in its title, a spare marked; past
// USER_BOUND_SHOWN the rest counted, every one in the list's title
function userBoundList(a) {
  const box = el("div", "user-bound");
  const bound = a.bound || [];
  // an id bound under two key groups is two users: each named with its
  // key (review M1)
  const twice = new Set(bound.filter((b, i) => bound.findIndex((x) => x.user === b.user) !== i).map((b) => b.user));
  const keyOf = (b) => twice.has(b.user) ? userKeyLabel(b) : "";
  const said = (b) => b.user + (keyOf(b) ? ` (${keyOf(b)})` : "") + (b.at && !b.at.startsWith("0001-") ? " · " + t("bound {when}", { when: stamp(b.at) }) : "") + (b.spare ? ` (${t("spare")})` : "");
  for (const b of bound.slice(0, USER_BOUND_SHOWN)) {
    const chip = el("span", "user-bound-u" + (b.spare ? " spare" : ""));
    chip.append(el("span", "user-id-v", b.user));
    if (keyOf(b)) chip.append(el("span", "user-bound-key", keyOf(b)));
    if (b.at && !b.at.startsWith("0001-")) {
      const when = el("span", "user-at", t("bound {when}", { when: stamp(b.at) }));
      when.title = ago(b.at);
      chip.append(when);
    }
    if (b.spare) chip.append(el("span", "user-at", t("spare")));
    chip.title = said(b);
    box.append(chip);
  }
  if (bound.length > USER_BOUND_SHOWN) box.append(el("span", "user-at", t("+{n} more", { n: bound.length - USER_BOUND_SHOWN })));
  box.title = bound.map(said).join("\n");
  return box;
}

function renderUserBinds() {
  const block = $("#userBindsBlock");
  if (!block) return;
  const out = userBinds;
  const accounts = $("#userBindAccounts"), list = $("#userBinds");
  accounts.replaceChildren();
  list.replaceChildren();
  // bound by user, shown with nobody bound too, for the page to say so
  const byUser = userBindMode?.mode === "user";
  if (!out || (!out.error && !out.total && !byUser)) {
    block.hidden = true;
    return;
  }
  block.hidden = false;
  $("#userBindsCount").textContent = out.error ? "" : String(out.total);
  accounts.hidden = !!out.error || !userAccounts.length;
  const mode = $("#userBindsMode");
  mode.textContent = out.error ? "" : userModeSays(userBindMode);
  mode.hidden = !mode.textContent;
  if (out.error) {
    list.append(el("div", "none", out.error));
    return;
  }

  for (const a of userAccounts) {
    const row = el("div", "row model user-account" + (a.gone ? " gone" : !a.outKnown || a.out ? " out" : ""));
    const who = el("div", "who");
    who.append(el("div", "name", a.account), el("div", "sub wraps", userAccountSays(a)));
    if (a.bound?.length) who.append(userBoundList(a));
    const n = t(a.users === 1 ? "{n} user" : "{n} users", { n: a.users });
    row.append(icon(a.icon || "generic"), who, el("span", "note", a.spares ? t("{users}, {n} as a spare", { users: n, n: a.spares }) : n), userToday(a, true));
    accounts.append(row);
  }

  // the search sits in the section head; typing asks again for the users
  // and redraws, the field kept, so it keeps its focus. A read still out
  // for words no longer typed is dropped as soon as they change.
  let q = $("#findUser");
  if (!q) {
    q = input(userQuery, t("Find a user…"));
    q.id = "findUser";
    q.className = "find";
    q.oninput = () => {
      userQuery = q.value;
      userBindsRead++;
      clearTimeout(userFindTimer);
      userFindTimer = setTimeout(loadUserBinds, 200);
    };
    q.onkeydown = (e) => {
      e.stopPropagation();
      if (e.key === "Escape" && q.value) { q.value = userQuery = ""; loadUserBinds(); }
    };
    $("#userBindsHead").append(q);
  }
  q.title = t("Words match a user, its account, its provider or its gateway key");
  q.hidden = out.total < 5 && !userQuery;

  const users = out.users || [];
  if (!out.total) {
    list.append(el("div", "none", t("No user is bound yet: a request with X-Magpie-User binds its user to an account")));
    return;
  }
  if (!users.length) {
    list.append(el("div", "none", t("No users match “{q}”", { q: userShownFor })));
    return;
  }
  for (const u of users) {
    const row = el("div", "row model user-bind");
    const who = el("div", "who");
    // its first account, then its spares in order, each with its state
    const seats = el("div", "sub wraps user-seats");
    seats.append(userSeatChip(u, u.account, u.seat));
    for (const sp of u.spares || []) seats.append(userSeatChip(u, sp.account, sp.seat));
    // each key it is bound under; their tiers once when they agree, else
    // each beside its key
    const tiers = u.keys.map(userTierOf);
    const same = tiers.every((x) => x === tiers[0]);
    const keys = u.keys.map((k, i) => userKeyLabel(k) + (!same && tiers[i] ? ` (${t("tier {tier}", { tier: tiers[i] })})` : "")).join(", ");
    const sub = el("div", "sub wraps", [u.providerName, keys, ...(same && tiers[0] ? [t("tier {tier}", { tier: tiers[0] })] : [])].join(" · "));
    // when it was first bound, under any key, as a date and how long ago
    // in its title (需求方 2026-11-13); a file edited by hand may leave the
    // time out
    if (u.at && !u.at.startsWith("0001-")) {
      const when = el("span", "user-at", " · " + t("bound {when}", { when: stamp(u.at) }));
      when.title = ago(u.at);
      sub.append(when);
    }
    // when it last sent the provider a request, under any key; none kept for one bound
    // before magpie noted it
    if (u.used && !u.used.startsWith("0001-")) {
      const used = el("span", "user-used", " · " + t("last used {when}", { when: ago(u.used) }));
      used.title = stamp(u.used);
      sub.append(used);
    }
    // the user's id, said as one by its "ID" mark (需求方 2026-11-13),
    // drawn by the style so the name's text is the id alone
    const name = el("div", "name user-id");
    name.append(el("span", "user-id-v", u.user));
    name.title = u.user; // a long id is cut short in its row
    who.append(name, seats, sub);
    row.append(icon(u.icon || "generic"), who, userToday(u), copyBtn(u.user, t("User id")));
    list.append(row);
  }
  if ((out.matched || 0) > users.length) {
    list.append(el("div", "none", t("Showing {n} of {total}; type to narrow them", { n: users.length, total: out.matched })));
  }
}
