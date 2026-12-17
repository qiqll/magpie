// An account's plan type and the renewal the user recorded for it (T-363,
// 需求方 2026-12-15), and the same for the IP its requests leave from. The
// plan type is the user's own, in place of the one its agent says
// (provider.AccountPlans, T-362), offered from its provider's plan list
// (state.sharePlans); the renewal is a state magpie knows — renewed, not
// renewed, expired — and when, kept for the account (providers.json) and
// for the IP its proxy goes out through (ips.json). app.js imports this
// when the row's pill is opened (acctRenewBox), so it weighs nothing on
// the core.

// what is typed, by provider and account, kept over the editor's redraws
// while its form is open
const acctRenewTyped = {};
const ACCT_RENEW_STATES = ["", "renewed", "unrenewed", "expired"];

// a time as a datetime-local box holds it, in the reader's zone
function acctRenewValue(iso) {
  if (!iso) return "";
  const d = new Date(iso), two = (n) => String(n).padStart(2, "0");
  return d.getFullYear() + "-" + two(d.getMonth() + 1) + "-" + two(d.getDate()) + "T" + two(d.getHours()) + ":" + two(d.getMinutes());
}
// a datetime-local box's value as the time posted, "" for none
const acctRenewISO = (v) => (v ? new Date(v).toISOString() : "");
// acctRenewSame: the box's value and a time kept are the same minute, so a
// save that left the box alone changes nothing (the box has no seconds)
const acctRenewSame = (v, iso) => (v ? new Date(v).getTime() : 0) === (iso ? Math.floor(new Date(iso).getTime() / 60000) * 60000 : 0);

// acctRenewEntry: the map's entry for an account, by its name in lower case
const acctRenewEntry = (m, user) => m?.[String(user).toLowerCase()];

// acctRenewIP: the IP the account's requests leave from, from /api/ips —
// the one a proxy of its is read as the exit of, or the one at its proxy's
// address; null for an account going out direct, with no proxy of its own,
// or none of the IPs listed. rev is the list's, to save it back.
function acctRenewIP(proxy, got) {
  if (!proxy || proxy === "direct" || !got) return null;
  const xs = got.ips || [];
  const x = xs.find((y) => (y.proxies || []).includes(proxy)) || (() => {
    let host = "";
    try { host = new URL(proxy.includes("://") ? proxy : "http://" + proxy).hostname.replace(/^\[|\]$/g, "").toLowerCase(); } catch { return null; }
    return xs.find((y) => String(y.ip || "").toLowerCase() === host) || null;
  })();
  return x ? { x, xs, rev: got.rev || "" } : null;
}

// a labelled field of the form
function acctRenewField(name, control) {
  const l = el("label", "acct-renew-f");
  l.append(el("span", "", t(name)), control);
  return l;
}

// acctRenewFill draws the form in box for account l of provider p: its
// plan type, its renewal, and its IP's once the list is read. save posts
// only what changed; done closes it.
window.acctRenewFill = function (box, p, l, done) {
  const key = p.id + "/" + String(l.user).toLowerCase();
  // one form at a time: another account's unsaved draft is no longer needed
  for (const k of Object.keys(acctRenewTyped)) if (k !== key) delete acctRenewTyped[k];
  const typed = acctRenewTyped[key] || (acctRenewTyped[key] = {});
  const own = acctRenewEntry(p.accountPlans, l.user) || "";
  const rec = acctRenewEntry(p.accountRenewals, l.user) || {};
  box.replaceChildren();
  box.dataset.provider = p.id;
  box.dataset.user = l.user;
  const head = el("div", "acct-renew-head");
  head.append(el("b", "", t("Plan type and renewal")), el("span", "acct-renew-who", l.user));
  box.append(head);

  // its plan type, from the provider's plans (state.sharePlans); a value
  // none lists is the account's own, kept as it is
  const plan = el("input", "acct-renew-plan");
  plan.type = "text";
  plan.autocomplete = "off";
  plan.maxLength = 64;
  plan.value = typed.plan ?? own;
  plan.placeholder = l.plan || "";
  plan.setAttribute("aria-label", t("Plan type"));
  plan.oninput = () => { typed.plan = plan.value; };
  const plans = state?.sharePlans?.[p.id] || [];
  const list = el("datalist");
  list.id = "acct-renew-plans-" + p.id;
  for (const x of plans) {
    const o = el("option");
    o.value = x;
    list.append(o);
  }
  plan.setAttribute("list", list.id);
  box.append(acctRenewField("Plan type", plan), list);

  // the renewal the user recorded: one of three states and a time. The
  // state is the app's own menu (no native select)
  const stOpts = ACCT_RENEW_STATES.map((x) => ({ v: x, name: t(x ? ACCT_RENEW_SAID[x] : "Not told"), note: "", literalName: true }));
  const stSaid = () => { const v = typed.state ?? (rec.state || ""); return t(v ? ACCT_RENEW_SAID[v] : "Not told"); };
  const st = el("button", "acct-renew-state");
  st.type = "button";
  st.setAttribute("aria-haspopup", "menu");
  st.setAttribute("aria-expanded", "false");
  st.setAttribute("aria-label", t("Renewal state"));
  st.value = typed.state ?? (rec.state || "");
  st.append(el("span", "", stSaid()));
  st.onclick = (e) => {
    e.stopPropagation();
    if (st.classList.contains("open")) return closeProtoMenu();
    openProtoMenu(st, stOpts, st.value, (v) => {
      typed.state = st.value = v;
      st.firstChild.textContent = stSaid();
    }, t("Renewal state"), "sess-menu");
  };
  const at = el("input", "acct-renew-at");
  at.type = "datetime-local";
  at.step = "60";
  at.value = typed.at ?? acctRenewValue(rec.at);
  at.setAttribute("aria-label", t("Renewal time"));
  at.oninput = () => { typed.at = at.value; };
  box.append(acctRenewField("Renewal state", st), acctRenewField("Renewal time", at));

  // its IP's renewal, once the list is read and its proxy matched
  const proxy = String(p.accountProxies?.[String(l.user).toLowerCase()] || p.proxy || "").trim();
  const said = el("div", "acct-renew-ip");
  box.append(said);
  let ipRec = null, ipSt = null, ipAt = null;
  if (proxy && proxy !== "direct") {
    said.textContent = t("Reading the IP its requests leave from…");
    api("ips").then((got) => {
      if (!box.isConnected || typed !== acctRenewTyped[key]) return;
      ipRec = acctRenewIP(proxy, got);
      said.replaceChildren();
      if (!ipRec) {
        said.textContent = t("No IP listed for its proxy: add it in Models › Proxy IPs");
        return;
      }
      const ip = ipRec.x, renew = ip.renew || {};
      said.dataset.ip = ip.ip;
      said.append(el("b", "", t("Its IP {ip}", { ip: ip.ip })), el("span", "acct-renew-who", ip.name || ""));
      const ipSaid = () => { const v = typed.ipState ?? (renew.state || ""); return t(v ? ACCT_RENEW_SAID[v] : "Not told"); };
      ipSt = el("button", "acct-renew-ip-state");
      ipSt.type = "button";
      ipSt.setAttribute("aria-haspopup", "menu");
      ipSt.setAttribute("aria-expanded", "false");
      ipSt.setAttribute("aria-label", t("The IP's renewal state"));
      ipSt.value = typed.ipState ?? (renew.state || "");
      ipSt.append(el("span", "", ipSaid()));
      ipSt.onclick = (e) => {
        e.stopPropagation();
        if (ipSt.classList.contains("open")) return closeProtoMenu();
        openProtoMenu(ipSt, stOpts, ipSt.value, (v) => {
          typed.ipState = ipSt.value = v;
          ipSt.firstChild.textContent = ipSaid();
        }, t("The IP's renewal state"), "sess-menu");
      };
      ipAt = el("input", "acct-renew-ip-at");
      ipAt.type = "datetime-local";
      ipAt.step = "60";
      ipAt.value = typed.ipAt ?? acctRenewValue(renew.at);
      ipAt.setAttribute("aria-label", t("The IP's renewal time"));
      ipAt.oninput = () => { typed.ipAt = ipAt.value; };
      said.append(acctRenewField("Renewal state", ipSt), acctRenewField("Renewal time", ipAt));
    }, () => {
      if (box.isConnected && typed === acctRenewTyped[key]) said.textContent = t("The IPs couldn't be read: its renewal is left as it is");
    });
  } else said.remove();

  // only what changed is posted; a refusal is said here and the form stays
  const fail = el("span", "acct-renew-err");
  const close = () => { delete acctRenewTyped[key]; done(); };
  const save = el("button", "text primary acct-renew-save", t("Save"));
  save.type = "button";
  save.onclick = async () => {
    if (save.classList.contains("busy")) return;
    save.classList.add("busy");
    fail.textContent = "";
    const nextPlan = plan.value.trim(), nextState = st.value, nextAt = acctRenewISO(at.value);
    const atChanged = !acctRenewSame(at.value, rec.at);
    try {
      let got = null;
      if (nextPlan !== own) got = await api("provider/accountplan", { id: p.id, account: l.user, plan: nextPlan });
      if (nextState !== (rec.state || "") || atChanged) {
        got = await api("provider/accountrenewal", { id: p.id, account: l.user, state: nextState, at: nextAt });
      }
      if (ipRec && (ipSt.value !== (ipRec.x.renew?.state || "") || !acctRenewSame(ipAt.value, ipRec.x.renew?.at))) {
        const renew = ipSt.value || acctRenewISO(ipAt.value)
          ? { ...(ipSt.value ? { state: ipSt.value } : {}), ...(acctRenewISO(ipAt.value) ? { at: acctRenewISO(ipAt.value) } : {}) }
          : null;
        await api("ips", { rev: ipRec.rev, ips: ipRec.xs.map((y) => ({ ip: y.ip, name: y.name, opened: y.opened, renew: y.ip === ipRec.x.ip ? renew : y.renew, proxies: y.proxies?.length ? y.proxies : undefined })) });
      }
      if (got) {
        providers = got;
        if (mode === "panel") panelAccts = providers;
      }
      close();
    } catch (e) {
      fail.textContent = t(e.message);
      save.classList.remove("busy");
    }
  };
  const no = el("button", "text acct-renew-cancel", t("Cancel"));
  no.type = "button";
  no.onclick = () => close();
  const acts = el("div", "acct-renew-acts");
  acts.append(fail, el("span", "grow"), save, no);
  box.append(acts);
};
