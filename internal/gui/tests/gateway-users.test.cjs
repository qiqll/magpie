// Run with Node's test runner and Playwright on the module path; see README.md.
// The Gateway page's User bindings: bound by user, shown with nobody
// bound yet and saying so; bound by session, hidden while nobody is; with
// users, each provider's accounts counted, as a first or a spare, each
// said out and until when, able to answer, or unknown (never able to
// answer when the serving magpie didn't say); the users with their first
// account and spares in order, each with its state, provider and gateway
// key; an account no longer on its provider said so; how the gateway
// binds said, by user with each tier's most accounts and how many share
// an account, a provider's own shares from Settings and one tier to an
// account (T-246), and when a seat is let go, and bound by
// session the bindings kept and shown as they are; each user's tier, the
// default for one bound before tiers; each user's last use, none said for
// one bound before it was kept; a search that asks again and keeps its focus and the accounts'
// states; a page of users said as such, and an unreadable file said,
// never shown as nobody. Bound by user, each of a user's accounts has an
// Unbind, confirmed first: cancelled, nothing is asked; confirmed, the
// account the page names is let go of and the list read again; a file
// that can't be changed said why; bound by session, none. A user bound
// under two gateway keys is one row, each key named with its tier, its
// accounts each once, each with one Unbind that lets go of it under every
// key (T-075: one user, one set of accounts), said in the confirmation.
// In every language, wide and narrow, in Chromium and WebKit.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");

const assets = path.resolve(__dirname, "../assets");
const at = new Date(Date.now() - 3 * 3600e3).toISOString();
// three hours off: untilText says "in 3h" however long the run takes
const back = new Date(Date.now() + 3 * 3600e3 + 10 * 60e3).toISOString();
// two hours ago: ago() says "2 hours ago" however long the run takes
const used = new Date(Date.now() - 2 * 3600e3 - 60e3).toISOString();
const providers = {
  providers: [{ id: "antigravity", name: "Antigravity", icon: "generic", models: [{ id: "m", name: "M", on: true }], agents: [] }],
  gateway: { running: true, window: true, mine: true, url: "http://127.0.0.1:3999", calls: [], groups: [] },
};
const seat = (p, a) => `${p}@${a}`;
const everyone = [
  { user: "1", provider: "antigravity", providerName: "Antigravity", account: "a@x.com", seat: seat("antigravity", "a@x.com"), spares: [{ account: "b@x.com", seat: seat("antigravity", "b@x.com"), at }], key: "k1", keyName: "Tenant A", at, tier: "pro", used, today: { calls: 42, tokens: 12345, cost: 1.5 } },
  { user: "2", provider: "antigravity", providerName: "Antigravity", account: "b@x.com", seat: seat("antigravity", "b@x.com"), spares: [{ account: "f@x.com", seat: seat("antigravity", "f@x.com"), at }], key: "k1", keyName: "Tenant A", at },
  { user: "3", provider: "antigravity", providerName: "Antigravity", account: "a@x.com", seat: seat("antigravity", "a@x.com"), spares: [{ account: "e@x.com", seat: seat("antigravity", "e@x.com"), at }], key: "", keyName: "", at, today: { calls: 1, tokens: 10, cost: 0, unpriced: 1 } },
  { user: "4", provider: "codex", providerName: "ChatGPT", account: "c@x.com", seat: seat("codex", "c@x.com"), key: "gone", keyName: "", keyGone: true, at },
  { user: "a-very-long-user-id-from-the-service-0123456789abcdef", provider: "codex", providerName: "ChatGPT", account: "c@x.com", seat: seat("codex", "c@x.com"), key: "k1", keyName: "Tenant A", at },
  // a key the list couldn't be read for: named by its id, not said removed
  { user: "6", provider: "codex", providerName: "ChatGPT", account: "c@x.com", seat: seat("codex", "c@x.com"), key: "0123456789abcdef", keyName: "", at: "0001-01-01T00:00:00Z" },
];
// one id under two gateway keys, as the server merges it: its accounts
// each once, and each key's binding with its tier
const merged = {
  user: "7", provider: "codex", providerName: "ChatGPT", account: "a@x.com", seat: seat("codex", "a@x.com"), spares: [{ account: "b@x.com", seat: seat("codex", "b@x.com"), at }], key: "k2", keyName: "Tenant B", at, tier: "free",
  keys: [
    { key: "k2", keyName: "Tenant B", seats: [seat("codex", "a@x.com"), seat("codex", "b@x.com")], at, tier: "free" },
    { key: "k1", keyName: "Tenant A", seats: [seat("codex", "a@x.com")], at, tier: "pro" },
  ],
};
// a user of one key as the server says it: its binding its only key's
const withKeys = (u) => u.keys ? u : { ...u, keys: [{ key: u.key, keyName: u.keyName, keyGone: u.keyGone, seats: [u.seat, ...(u.spares || []).map((s) => s.seat)], at: u.at, tier: u.tier, used: u.used }] };
// user-tiers.json as the serving magpie holds to it
const tiers = { default: "free", tiers: [{ name: "free", credits: 1000, max_accounts: 2, share: 2 }, { name: "pro", credits: 5000, max_accounts: 4, share: 1 }, { name: "team", credits: 0, max_accounts: 6, share: 0 }], aliases: { 1: "free", 4: "pro", P: "pro" } };
const accounts = [
  { provider: "antigravity", providerName: "Antigravity", account: "a@x.com", seat: seat("antigravity", "a@x.com"), users: 2, spares: 0, out: "quota", outUntil: back, outKnown: true,
    bound: [{ user: "1", at, key: "k1", keyName: "Tenant A" }, { user: "3", at }, { user: "1", at }], today: { calls: 7, tokens: 900, cost: 0.25 } },
  { provider: "antigravity", providerName: "Antigravity", account: "b@x.com", seat: seat("antigravity", "b@x.com"), users: 2, spares: 1, outKnown: true,
    bound: [{ user: "2", at }, { user: "1", at, spare: true }] },
  // more users than its row names: the rest counted; one bound without a time says none
  { provider: "codex", providerName: "ChatGPT", account: "c@x.com", seat: seat("codex", "c@x.com"), users: 10, spares: 0, gone: true, outKnown: false,
    bound: [...Array(9)].map((_, i) => ({ user: "u" + i, at })).concat([{ user: "6" }]) },
  { provider: "removed", providerName: "removed", account: "d@x.com", seat: seat("removed", "d@x.com"), users: 1, spares: 0, gone: true, providerGone: true, outKnown: false },
  // the serving magpie didn't say what rests: unknown, never "can answer"
  { provider: "antigravity", providerName: "Antigravity", account: "e@x.com", seat: seat("antigravity", "e@x.com"), users: 1, spares: 1, outKnown: false },
  { provider: "antigravity", providerName: "Antigravity", account: "f@x.com", seat: seat("antigravity", "f@x.com"), users: 1, spares: 1, out: "rate", outModel: "m-1", outKnown: true },
  // its time passed while the page kept it (a search): unknown again
  { provider: "antigravity", providerName: "Antigravity", account: "g@x.com", seat: seat("antigravity", "g@x.com"), users: 1, spares: 0, out: "restricted", outUntil: new Date(Date.now() - 60e3).toISOString(), outKnown: true },
];

function serve(lang, users) {
  return async (route) => {
    const url = new URL(route.request().url());
    const json = (data, status = 200) => route.fulfill({ status, json: data });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"${lang}",theme:"light",web:true};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json({ agents: [], profiles: [], settings: { lang, theme: "light" } });
    if (url.pathname === "/api/providers") return json(providers);
    if (url.pathname === "/api/groups") return json({ groups: [] });
    if (url.pathname === "/api/gateway/trace") return url.searchParams.get("wait") ? new Promise(() => {}) : json({ mine: true, now: new Date().toISOString(), seq: 1, totals: {}, routes: [] });
    if (url.pathname === "/api/gateway/users/unbind") {
      const body = route.request().postDataJSON();
      users.unbinds.push(body);
      if (users.unbindError) return json({ error: "user-accounts.json can't be changed: it doesn't read, and is left as it is", why: "it doesn't read, and is left as it is" }, 400);
      // the seat let go of, under every key: the spare its first, one
      // left with none gone
      users.all = users.all.flatMap((u) => {
        if (u.keys && u.user === body.user && u.provider === body.provider) {
          const keys = u.keys.map((k) => ({ ...k, seats: k.seats.filter((x) => x !== body.seat) })).filter((k) => k.seats.length);
          // the row again from the keys left: its accounts each once
          const named = Object.fromEntries([{ account: u.account, seat: u.seat }, ...(u.spares || [])].map((x) => [x.seat, x.account]));
          const seats = [...new Set(keys.flatMap((k) => k.seats))];
          if (!seats.length) return [];
          return [{ ...u, keys, account: named[seats[0]], seat: seats[0], spares: seats.slice(1).map((x) => ({ account: named[x], seat: x, at: u.at })) }];
        }
        if (u.user !== body.user || u.provider !== body.provider) return [u];
        const seats = [{ account: u.account, seat: u.seat, at: u.at }, ...(u.spares || [])].filter((x) => x.seat !== body.seat);
        return seats.length ? [{ ...u, account: seats[0].account, seat: seats[0].seat, spares: seats.slice(1) }] : [];
      });
      return json({ unbound: true });
    }
    if (url.pathname === "/api/gateway/users") {
      users.asked.push(url.searchParams.get("q") || "");
      if (users.error) return json({ error: "user-accounts.json can't be read: unexpected end of JSON input", why: "unexpected end of JSON input" }, 400);
      const words = (url.searchParams.get("q") || "").toLowerCase().split(/\s+/).filter(Boolean);
      const hay = (u) => `${u.user} ${u.account} ${(u.spares || []).map((s) => s.account).join(" ")} ${u.providerName} ${(u.keys || [u]).map((k) => k.keyName).join(" ")}`.toLowerCase();
      const hit = users.all.filter((u) => words.every((w) => hay(u).includes(w)));
      // a search leaves the accounts and the mode out, as the server does
      const out = { total: users.all.length, matched: hit.length + (users.more || 0), users: hit.map(withKeys) };
      if (!url.searchParams.get("q")) Object.assign(out, { accounts: users.all.length ? accounts : [], mode: users.mode, tiers: users.tiers, idleHours: users.idleHours, providerShares: users.providerShares, planShares: users.planShares, sharesUnknown: users.sharesUnknown, oneTier: users.oneTier });
      return json(out);
    }
    if (url.pathname.startsWith("/api/")) return json({});
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    await route.fulfill({ body: await fs.readFile(file), contentType });
  };
}

const words = {
  en: {
    underEach: "Under each of its gateway keys: ", unbindSpare: "Its first account stays its first, and its other spares stay.", unbind: "Unbind", unbindTitle: "Unbind a@x.com from 1?", unbindOthers: "Its other accounts stay, the next one its first, and take its requests.", unbindOnly: "It is the user's only account of ChatGPT: its next request binds it afresh.", unbound: "1 let go of a@x.com", unbindCant: "user-accounts.json can't be changed: it doesn't read",
    head: "User bindings", two: "2 users", gone: "no longer on its provider", provGone: "no longer in magpie", none: "without a gateway key", removed: "a removed gateway key", keyID: "gateway key 01234567", bound: "bound", match: "No users match “nobody”", more: "Showing 6 of 300", unread: "user-accounts.json can't be read: unexpected end",
    out: "out · quota used up · back in 3h", can: "can answer", unknown: "status unknown", model: "out · rate limited for m-1", spareNote: "2 users, 1 as a spare", first: "first", spare: "spare",
    shares: "ChatGPT, from Settings › Growth policy: free: each shared by up to 10 · team: each its own alone.",  planShares: "ChatGPT, from Settings › Growth policy, by plan type: pro: free: each its own alone.", oneTier: "An account is shared only by users of one tier.", sharesUnknown: "Settings' users per account by provider can't be read, so a provider may hold to other shares than these.",
    byUser: "Bound by user: accounts of each provider each user may have, by its tier: free (1) up to 2, each shared by up to 2 (default) · pro (4, P) up to 4, each its own alone · team up to 6, shared by any number. A user that sends a provider nothing for 60 hours lets go of its accounts there.", byUserNoIdle: "Bound by user: accounts of each provider each user may have, by its tier: free (1) up to 2, each shared by up to 2 (default) · pro (4, P) up to 4, each its own alone · team up to 6, shared by any number.", empty: "No user is bound yet", lastUsed: "last used 2 hours ago", tierPro: "tier pro", tierFree: "tier free", tiersUnknown: "Bound by user; the tiers in user-tiers.json are unknown.", off: "Binding by user is off (start option --bind=user)",
  },
  zh: {
    underEach: "该用户的每个网关密钥下都解绑：", unbindSpare: "它的主账号仍是主账号，其他备用账号也保留。", unbind: "解绑", unbindTitle: "为 1 解绑 a@x.com？", unbindOthers: "它的其他账号保留，下一个成为主账号，承接它的请求。", unbindOnly: "这是该用户在 ChatGPT 下唯一的账号：它的下一次请求会重新绑定。", unbound: "1 已解绑 a@x.com", unbindCant: "无法修改 user-accounts.json：it doesn't read",
    head: "用户绑定", two: "2 个用户", gone: "已不在该供应商下", provGone: "已不在 magpie 中", none: "未使用网关密钥", removed: "已删除的网关密钥", keyID: "网关密钥 01234567", bound: "绑定", match: "没有和“nobody”匹配的用户", more: "显示 300 个中的 6 个", unread: "无法读取 user-accounts.json：unexpected end",
    out: "暂不可用 · 额度用尽 · 3 小时后恢复", can: "可用", unknown: "状态未知", model: "暂不可用 · m-1 限流", spareNote: "2 个用户，其中 1 个作为备用", first: "主账号", spare: "备用",
    shares: "ChatGPT，按设置 › 成长策略：free：每个号最多 10 人共用 · team：每个号独占。",  planShares: "ChatGPT，按设置 › 成长策略按套餐类型：pro：free：每个号独占。", oneTier: "一个账号只由同一等级的用户共用。", sharesUnknown: "设置中按供应商的每个账号用户数读不了，某个供应商实际用的共用人数可能与上面不同。",
    byUser: "按用户绑定：每个用户在每个供应商下的账号上限按等级：free (1) 最多 2 个，每个号最多 2 人共用（默认） · pro (4, P) 最多 4 个，每个号独占 · team 最多 6 个，共用人数不限。 用户 60 小时没有向某个供应商发请求，会让出在那里的账号。", byUserNoIdle: "按用户绑定：每个用户在每个供应商下的账号上限按等级：free (1) 最多 2 个，每个号最多 2 人共用（默认） · pro (4, P) 最多 4 个，每个号独占 · team 最多 6 个，共用人数不限。", empty: "还没有用户被绑定", lastUsed: "最后使用 2小时前", tierPro: "等级 pro", tierFree: "等级 free", tiersUnknown: "按用户绑定；user-tiers.json 中的等级未知。", off: "按用户绑定未开启（启动参数 --bind=user）",
  },
  "zh-TW": {
    underEach: "該使用者的每個閘道金鑰下都解除綁定：", unbindSpare: "它的主帳號仍是主帳號，其他備用帳號也保留。", unbind: "解綁", unbindTitle: "為 1 解除綁定 a@x.com？", unbindOthers: "它的其他帳號保留，下一個成為主帳號，承接它的請求。", unbindOnly: "這是該使用者在 ChatGPT 下唯一的帳號：它的下一次請求會重新綁定。", unbound: "1 已解除綁定 a@x.com", unbindCant: "無法修改 user-accounts.json：it doesn't read",
    head: "使用者綁定", two: "2 位使用者", gone: "已不在該供應商下", provGone: "已不在 magpie 中", none: "未使用閘道金鑰", removed: "已刪除的閘道金鑰", keyID: "閘道金鑰 01234567", bound: "綁定", match: "沒有和「nobody」匹配的使用者", more: "顯示 300 位中的 6 位", unread: "無法讀取 user-accounts.json：unexpected end",
    out: "暫不可用 · 額度用盡 · 3 小時後恢復", can: "可用", unknown: "狀態未知", model: "暫不可用 · m-1 限流", spareNote: "2 位使用者，其中 1 位作為備用", first: "主帳號", spare: "備用",
    shares: "ChatGPT，依設定 › 成長策略：free：每個帳號最多 10 人共用 · team：每個帳號獨占。",  planShares: "ChatGPT，依設定 › 成長策略按方案類型：pro：free：每個帳號獨占。", oneTier: "一個帳號只由同一等級的使用者共用。", sharesUnknown: "設定中依供應商的每個帳號使用者數無法讀取，某個供應商實際採用的共用人數可能與上面不同。",
    byUser: "依使用者綁定：每位使用者在每個供應商下的帳號上限依等級：free (1) 最多 2 個，每個帳號最多 2 人共用（預設） · pro (4, P) 最多 4 個，每個帳號獨占 · team 最多 6 個，共用人數不限。 使用者 60 小時沒有向某個供應商發送請求，會讓出在那裡的帳號。", byUserNoIdle: "依使用者綁定：每位使用者在每個供應商下的帳號上限依等級：free (1) 最多 2 個，每個帳號最多 2 人共用（預設） · pro (4, P) 最多 4 個，每個帳號獨占 · team 最多 6 個，共用人數不限。", empty: "還沒有使用者被綁定", lastUsed: "最後使用 2小時前", tierPro: "等級 pro", tierFree: "等級 free", tiersUnknown: "依使用者綁定；user-tiers.json 中的等級未知。", off: "依使用者綁定未開啟（啟動參數 --bind=user）",
  },
  ja: {
    underEach: "このユーザーのすべてのゲートウェイキーで解除します：", unbindSpare: "最初のアカウントはそのまま最初のアカウントで、ほかの予備も残ります。", unbind: "解除", unbindTitle: "1 から a@x.com の割り当てを解除しますか？", unbindOthers: "ほかのアカウントは残り、次のものが最初のアカウントになってリクエストを受けます。", unbindOnly: "このユーザーの ChatGPT での唯一のアカウントです：次のリクエストで改めて割り当てられます。", unbound: "1 から a@x.com の割り当てを解除しました", unbindCant: "user-accounts.json を変更できません：it doesn't read",
    head: "ユーザーの割り当て", two: "2 ユーザー", gone: "プロバイダにもうありません", provGone: "magpie にもうありません", none: "ゲートウェイキーなし", removed: "削除されたゲートウェイキー", keyID: "ゲートウェイキー 01234567", bound: "割り当て", match: "「nobody」に一致するユーザーはいません", more: "300 件中 6 件を表示中", unread: "user-accounts.json を読み込めません：unexpected end",
    out: "利用不可 · クォータ切れ · 3 時間後に復帰", can: "利用可能", unknown: "状態は不明", model: "利用不可 · m-1 でレート制限", spareNote: "2 ユーザー（うち 1 は予備）", first: "最初", spare: "予備",
    shares: "ChatGPT（設定 › 成長ポリシー）：free：各アカウントを最大 10 人で共有 · team：各アカウントを専有。",  planShares: "ChatGPT（設定 › 成長ポリシー、プラン別）：pro：free：各アカウントを専有。", oneTier: "1 つのアカウントを共有するのは同じティアのユーザーだけです。", sharesUnknown: "設定のプロバイダー別アカウントあたりユーザー数を読み込めないため、プロバイダーによっては上記と異なる共有人数が使われている可能性があります。",
    byUser: "ユーザーごとに割り当て：各ユーザーのプロバイダごとのアカウント上限はティアで決まります：free (1) 最大 2、各アカウントを最大 2 人で共有（デフォルト） · pro (4, P) 最大 4、各アカウントを専有 · team 最大 6、共有人数は無制限。 60 時間プロバイダにリクエストを送らなかったユーザーは、そのアカウントを手放します。", byUserNoIdle: "ユーザーごとに割り当て：各ユーザーのプロバイダごとのアカウント上限はティアで決まります：free (1) 最大 2、各アカウントを最大 2 人で共有（デフォルト） · pro (4, P) 最大 4、各アカウントを専有 · team 最大 6、共有人数は無制限。", empty: "まだ割り当てられたユーザーはいません", lastUsed: "最終利用 2 時間前", tierPro: "ティア pro", tierFree: "ティア free", tiersUnknown: "ユーザーごとに割り当て。user-tiers.json のティアは不明です。", off: "ユーザーごとの割り当てはオフです（起動オプション --bind=user）",
  },
  de: {
    underEach: "Unter jedem seiner Zugangsschlüssel: ", unbindSpare: "Sein erstes Konto bleibt sein erstes, und seine anderen Ersatzkonten bleiben.", unbind: "Lösen", unbindTitle: "a@x.com von 1 lösen?", unbindOthers: "Seine anderen Konten bleiben; das nächste wird sein erstes und übernimmt seine Anfragen.", unbindOnly: "Es ist das einzige Konto des Nutzers bei ChatGPT: seine nächste Anfrage bindet ihn neu.", unbound: "a@x.com von 1 gelöst", unbindCant: "user-accounts.json kann nicht geändert werden: it doesn't read",
    head: "Nutzerbindungen", two: "2 Nutzer", gone: "nicht mehr beim Anbieter", provGone: "nicht mehr in magpie", none: "ohne Zugangsschlüssel", removed: "ein entfernter Zugangsschlüssel", keyID: "Zugangsschlüssel 01234567", bound: "gebunden", match: "Keine Nutzer passen zu „nobody“", more: "6 von 300 angezeigt", unread: "user-accounts.json kann nicht gelesen werden: unexpected end",
    out: "nicht verfügbar · Kontingent aufgebraucht · zurück in 3 Std.", can: "verfügbar", unknown: "Status unbekannt", model: "nicht verfügbar · Rate-Limit für m-1", spareNote: "2 Nutzer, 1 als Ersatz", first: "erstes", spare: "Ersatz",
    shares: "ChatGPT, aus Einstellungen › Wachstumsregel: free: jedes von bis zu 10 Nutzern geteilt · team: jedes Konto nur für einen Nutzer.",  planShares: "ChatGPT, aus Einstellungen › Wachstumsregel nach Plantyp: pro: free: jedes Konto nur für einen Nutzer.", oneTier: "Ein Konto wird nur von Nutzern derselben Stufe geteilt.", sharesUnknown: "Die Nutzer pro Konto nach Anbieter in den Einstellungen sind nicht lesbar, daher kann ein Anbieter andere Teilungen nutzen als diese.",
    byUser: "Nach Nutzer gebunden: Konten je Anbieter für jeden Nutzer nach seiner Stufe: free (1) bis zu 2, jedes von bis zu 2 Nutzern geteilt (Standard) · pro (4, P) bis zu 4, jedes Konto nur für einen Nutzer · team bis zu 6, von beliebig vielen Nutzern geteilt. Ein Nutzer, der einem Anbieter 60 Stunden lang nichts sendet, gibt seine Konten dort frei.", byUserNoIdle: "Nach Nutzer gebunden: Konten je Anbieter für jeden Nutzer nach seiner Stufe: free (1) bis zu 2, jedes von bis zu 2 Nutzern geteilt (Standard) · pro (4, P) bis zu 4, jedes Konto nur für einen Nutzer · team bis zu 6, von beliebig vielen Nutzern geteilt.", empty: "Noch kein Nutzer gebunden", lastUsed: "zuletzt genutzt vor 2 Stunden", tierPro: "Stufe pro", tierFree: "Stufe free", tiersUnknown: "Nach Nutzer gebunden; die Stufen in user-tiers.json sind unbekannt.", off: "Bindung nach Nutzer ist aus (Startoption --bind=user)",
  },
};

for (const engine of (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"])) {
  for (const lang of Object.keys(words)) {
    for (const width of [960, 420]) {
      test(`${engine} ${lang} ${width}px: User bindings`, async (t) => {
        assert(["chromium", "webkit"].includes(engine), "BROWSER must be chromium or webkit");
        const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
        const context = await browser.newContext({ viewport: { width, height: 900 }, reducedMotion: "reduce" });
        const page = await context.newPage();
        page.setDefaultTimeout(5000);
        const errors = [];
        page.on("pageerror", (e) => errors.push(e.message));
        const users = { all: [], asked: [], unbinds: [], mode: "user", tiers, idleHours: 60 };
        await page.route("**/*", serve(lang, users));
        t.after(async () => {
          if (process.env.ARTIFACT_DIR) {
            await fs.mkdir(process.env.ARTIFACT_DIR, { recursive: true });
            await page.screenshot({ path: path.join(process.env.ARTIFACT_DIR, `${engine}-${lang}-${width}-gateway-users.png`), fullPage: true });
          }
          await browser.close();
        });
        const w = words[lang];
        const text = async (l) => (await l.textContent()).replace(/\s+/g, " ").trim();

        // nobody bound, by session: the section stays hidden
        users.mode = "session";
        await page.goto("http://magpie.test/?view=gateway");
        await page.locator("#gateway .name").waitFor();
        await page.waitForFunction(() => typeof userBinds !== "undefined" && userBinds !== null);
        assert(await page.locator("#userBindsBlock").evaluate((b) => b.hidden), "hidden while nobody is bound, by session");
        // nobody bound, by user: shown, how it binds said, and nobody yet
        users.mode = "user";
        await page.reload();
        await page.locator("#userBinds .none").waitFor();
        assert(!(await page.locator("#userBindsBlock").evaluate((b) => b.hidden)), "shown by user with nobody bound");
        assert.equal(await text(page.locator("#userBindsMode")), w.byUser);
        assert((await text(page.locator("#userBinds .none"))).startsWith(w.empty), "nobody bound yet is said");
        assert.equal((await page.locator("#userBindsCount").textContent()).trim(), "0");

        // users: accounts counted, users with account, provider and key
        users.all = everyone;
        await page.reload();
        await page.locator("#userBinds .user-bind").first().waitFor();
        const block = page.locator("#userBindsBlock");
        assert.equal((await block.locator(".row-head .label").textContent()).trim(), w.head);
        assert.equal((await page.locator("#userBindsCount").textContent()).trim(), "6");
        assert.equal(await text(page.locator("#userBindsMode")), w.byUser, "how the gateway binds, and the most accounts");
        const accountRows = page.locator("#userBindAccounts .user-account");
        assert.equal(await accountRows.count(), 7);
        assert.equal((await accountRows.nth(0).locator(".note").textContent()).trim(), w.two);
        assert.match(await accountRows.nth(2).textContent(), new RegExp(w.gone));
        assert(await accountRows.nth(2).evaluate((r) => r.classList.contains("gone")));
        assert.match(await accountRows.nth(3).textContent(), new RegExp(w.provGone));

        // each account's state: out until when, able to answer, unknown
        const sub = (i) => text(accountRows.nth(i).locator(".sub"));
        assert.equal(await sub(0), `Antigravity · ${w.out}`, "out, and until when");
        assert.equal(await sub(1), `Antigravity · ${w.can}`);
        assert.equal(await sub(4), `Antigravity · ${w.unknown}`, "not told is unknown, never able to answer");
        assert.equal(await sub(5), `Antigravity · ${w.model}`, "one model out says which");
        assert.equal(await sub(6), `Antigravity · ${w.unknown}`, "a time passed is unknown, never able to answer");
        assert.equal((await accountRows.nth(1).locator(".note").textContent()).trim(), w.spareNote);
        // each account names its users, the date each was bound to it with
        // how long ago in its title, a spare marked; and what went through
        // it today, "—" for nothing (需求方 2026-11-13)
        const boundOf = (i) => accountRows.nth(i).locator(".user-bound-u .user-id-v").allTextContents();
        assert.deepEqual(await boundOf(0), ["1", "3", "1"]);
        // one id under two key groups names each one's key; an id once names none (review M1)
        assert.deepEqual(await accountRows.nth(0).locator(".user-bound-u").evaluateAll((cs) => cs.map((c) => c.querySelector(".user-bound-key")?.textContent || "")),
          ["Tenant A", "", await page.evaluate(() => t("without a gateway key"))]);
        assert.deepEqual(await boundOf(1), ["2", "1"]);
        const aChip = accountRows.nth(0).locator(".user-bound-u").first();
        assert.equal(await aChip.locator(".user-at").textContent(), await page.evaluate((a) => t("bound {when}", { when: stamp(a) }), at));
        assert.equal(await aChip.locator(".user-at").getAttribute("title"), await page.evaluate((a) => ago(a), at));
        assert.deepEqual(await accountRows.nth(1).locator(".user-bound-u").evaluateAll((cs) => cs.map((c) => c.classList.contains("spare"))), [false, true]);
        assert.equal(await accountRows.nth(1).locator(".user-bound-u.spare .user-at").last().textContent(), await page.evaluate(() => t("spare")));
        assert.equal(await accountRows.nth(2).locator(".user-bound-u").count(), 8);
        assert.equal(await accountRows.nth(2).locator(".user-bound > .user-at").textContent(), await page.evaluate(() => t("+{n} more", { n: 2 })));
        assert.match(await accountRows.nth(2).locator(".user-bound").getAttribute("title"), /^u0 · .*\n6$/s, "every user in the list's title, one with no time without one");
        assert.equal(await accountRows.nth(3).locator(".user-bound").count(), 0, "an account a page has no users of names none");
        assert.equal(await accountRows.nth(0).locator(".user-today b").textContent(), "$0.250");
        assert.equal(await accountRows.nth(0).locator(".user-today-n").textContent(), await page.evaluate(() => t("{n} req · {tok} tok", { n: fmtN(7), tok: fmtN(900) })));
        assert.equal(await accountRows.nth(1).locator(".user-today.idle b").textContent(), "—");
        for (const [i, out] of [[0, true], [1, false], [4, true], [5, true]]) {
          assert.equal(await accountRows.nth(i).evaluate((r) => r.classList.contains("out")), out, `account ${i} marked out`);
        }

        const userRows = page.locator("#userBinds .user-bind");
        assert.equal(await userRows.count(), 6);
        const first = await text(userRows.nth(0));
        assert(first.includes("Antigravity · Tenant A"), first);
        assert(first.includes(w.tierPro), `the tier its last request named: ${first}`);
        assert((await text(userRows.nth(1))).includes(w.tierFree), "one bound before tiers is of the default tier");
        assert.match(first, new RegExp(w.bound));
        // Intl spaces "2 小時前" in one engine and not the other
        assert(first.replace(/\s/g, "").includes(w.lastUsed.replace(/\s/g, "")), `its last use: ${first}`);
        assert.equal(await userRows.nth(1).locator(".user-used").count(), 0, "no last use said for one bound before it was kept");
        // its first, then its spares in order, each with its state
        const chips = userRows.nth(0).locator(".user-seat");
        assert.equal(await chips.count(), 2);
        assert.equal(await text(chips.nth(0)), `a@x.com (${w.first} · ${w.out})`);
        assert.equal(await text(chips.nth(1)), `b@x.com (${w.spare} · ${w.can})`);
        assert.deepEqual(await chips.evaluateAll((cs) => cs.map((c) => [...c.classList].filter((k) => k !== "user-seat").join(" "))), ["first out", "spare"]);
        assert.equal(await text(userRows.nth(2).locator(".user-seat").nth(1)), `e@x.com (${w.spare} · ${w.unknown})`);
        assert.equal(await text(userRows.nth(3).locator(".user-seat")), `c@x.com (${w.first} · ${w.gone})`);
        assert.match(await userRows.nth(2).textContent(), new RegExp(w.none));
        assert.match(await userRows.nth(3).textContent(), new RegExp(w.removed));
        const unknownKey = await userRows.nth(5).textContent();
        assert.match(unknownKey, new RegExp(w.keyID), "a key not known to be removed is named by its id");
        assert.doesNotMatch(unknownKey, new RegExp(w.removed));
        assert.doesNotMatch(unknownKey, new RegExp(w.bound), "no time is said for a binding without one");
        assert.equal(await userRows.nth(0).locator("button.copy").count(), 1, "the user's id has a copy button");
        // its id said as one, and its use today at the right; one that sent
        // nothing today says "—" (需求方 2026-11-13)
        assert.equal(await userRows.nth(0).locator(".user-id-v").textContent(), "1");
        assert.equal(await userRows.nth(0).locator(".user-today b").textContent(), "$1.50");
        assert.equal(await userRows.nth(0).locator(".user-today-n").textContent(), await page.evaluate(() => t("{n} req · {tok} tok", { n: fmtN(42), tok: fmtN(12345) })));
        assert.equal(await userRows.nth(1).locator(".user-today.idle b").textContent(), "—");
        // calls with no known price only are no $0 (review M1)
        assert.equal(await userRows.nth(2).locator(".user-today b").textContent(), "—");
        assert.equal(await userRows.nth(2).locator(".user-today.idle").count(), 0);
        // the bound time is its date, how long ago in its title
        assert.equal(await userRows.nth(0).locator(".user-at").getAttribute("title"), await page.evaluate((a) => ago(a), at));

        // nothing runs past the page's width, the long id included
        const over = await page.locator("#view-gateway").evaluate((v) => {
          const r = v.getBoundingClientRect();
          return [...v.querySelectorAll("#userBindsBlock *")].filter((e) => e.getBoundingClientRect().right > r.right + 1).map((e) => e.className || e.tagName);
        });
        assert.deepEqual(over, [], "nothing runs past the page");

        // the search asks again, narrows, keeps its focus and the states;
        // Escape clears it
        const find = page.locator("#findUser");
        assert(await find.isVisible(), "five users have a search");
        await find.click();
        await find.pressSequentially("f@x");
        await page.waitForFunction(() => document.querySelectorAll("#userBinds .user-bind").length === 1);
        assert.equal(await text(userRows.nth(0).locator(".name").first()), "2", "a spare's account matches");
        assert.equal(await text(userRows.nth(0).locator(".user-seat").nth(1)), `f@x.com (${w.spare} · ${w.model})`, "a search keeps the accounts' states");
        assert.equal(await accountRows.count(), 7, "a search keeps the accounts the page has");
        assert.equal(await text(page.locator("#userBindsMode")), w.byUser, "and how the gateway binds");
        assert((await text(userRows.nth(0))).includes(w.tierFree), "a search keeps the default tier");
        assert(await find.evaluate((f) => document.activeElement === f), "typing keeps the search's focus");
        assert(users.asked.includes("f@x"), "the words go to the server");
        await find.fill("nobody");
        await page.locator("#userBinds .none").waitFor();
        assert.match(await page.locator("#userBinds .none").textContent(), new RegExp(w.match));
        await find.press("Escape");
        await page.waitForFunction(() => document.querySelectorAll("#userBinds .user-bind").length === 6);
        assert.equal(await find.inputValue(), "");

        // more than a page: said, with how many match
        users.more = 294;
        await find.fill("x");
        await page.waitForFunction(() => /300/.test(document.querySelector("#userBinds")?.textContent || ""));
        assert.match(await page.locator("#userBinds .none").last().textContent(), new RegExp(w.more));
        users.more = 0;

        // Unbind, bound by user: each account has one; confirmed first
        // the list read again for no words, not the one "x" matched
        await find.fill("");
        await page.waitForFunction(() => userShownFor === "" && document.querySelectorAll("#userBinds .user-bind").length === 6);
        assert.equal(await userRows.nth(0).locator(".user-unbind").count(), 2, "the first and the spare each have an Unbind");
        assert.equal(await text(userRows.nth(0).locator(".user-unbind").first()), w.unbind);
        const dialog = page.locator("dialog.action-confirm");
        // one with no other account: said it is bound afresh
        await userRows.nth(3).locator(".user-unbind").click();
        await dialog.waitFor();
        assert.equal(await text(dialog.locator("p")), w.unbindOnly);
        await dialog.locator(".bar button").first().click();
        await dialog.waitFor({ state: "detached" });
        // cancelled: nothing asked
        await userRows.nth(0).locator(".user-unbind").first().click();
        await dialog.waitFor();
        assert.equal(await text(dialog.locator("h2")), w.unbindTitle);
        assert.equal(await text(dialog.locator("p")), w.unbindOthers);
        await dialog.locator(".bar button").first().click();
        await dialog.waitFor({ state: "detached" });
        // a spare: its first stays
        await userRows.nth(0).locator(".user-unbind").nth(1).click();
        await dialog.waitFor();
        assert.equal(await text(dialog.locator("p")), w.unbindSpare);
        await dialog.locator(".bar button").first().click();
        await dialog.waitFor({ state: "detached" });
        assert.deepEqual(users.unbinds, [], "cancelled, nothing is asked");
        // confirmed: the account the page names, and the list read again
        await userRows.nth(0).locator(".user-unbind").first().click();
        await dialog.locator(".bar button").last().click();
        await page.waitForFunction(() => document.querySelectorAll("#userBinds .user-bind")[0]?.querySelectorAll(".user-seat").length === 1);
        // its row's key, which names the user's group of keys (T-089): under
        // every key of the group
        assert.deepEqual(users.unbinds, [{ key: "k1", provider: "antigravity", user: "1", seat: "antigravity@a@x.com" }], "its row's key: under every one of its group");
        assert((await text(userRows.nth(0).locator(".user-seat"))).startsWith(`b@x.com (${w.first}`), "the spare is its first");
        assert.equal(await text(page.locator("#status")), w.unbound);
        // a file that can't be changed: said why, in the reader's language
        users.unbindError = true;
        await userRows.nth(0).locator(".user-unbind").click();
        await dialog.locator(".bar button").last().click();
        await page.waitForFunction((cant) => document.querySelector("#status")?.textContent.startsWith(cant), w.unbindCant);
        users.unbindError = false;

        // one id under two keys: one row, each key named with its tier,
        // its accounts each once, the first under any key first
        users.all = [merged];
        users.unbinds.length = 0;
        await page.reload();
        await page.waitForFunction(() => document.querySelectorAll("#userBinds .user-bind").length === 1);
        assert.equal((await page.locator("#userBindsCount").textContent()).trim(), "1");
        assert((await text(userRows.nth(0).locator(".sub").last())).startsWith(`ChatGPT · Tenant B (${w.tierFree}), Tenant A (${w.tierPro})`), "each key, with its tier");
        const mchips = userRows.nth(0).locator(".user-seat");
        assert.deepEqual(await mchips.evaluateAll((cs) => cs.map((c) => c.querySelector(".name").textContent + " " + [...c.classList].filter((k) => k !== "user-seat" && k !== "out").join(" "))), ["a@x.com first", "b@x.com spare"]);
        // one Unbind an account, naming its row's first key: it is let go
        // of under every key of the row, as the confirmation says
        const held = userRows.nth(0).locator(".user-seat-held");
        assert.deepEqual(await held.nth(0).locator(".user-unbind").allTextContents(), [w.unbind]);
        assert.deepEqual(await held.nth(1).locator(".user-unbind").allTextContents(), [w.unbind]);
        await held.nth(1).locator(".user-unbind").click();
        await dialog.waitFor();
        assert.equal(await text(dialog.locator("p")), `${w.underEach}${w.unbindSpare}`);
        await dialog.locator(".bar button").first().click();
        await dialog.waitFor({ state: "detached" });
        await held.nth(0).locator(".user-unbind").click();
        await dialog.waitFor();
        assert.equal(await text(dialog.locator("p")), `${w.underEach}${w.unbindOthers}`);
        await dialog.locator(".bar button").last().click();
        // let go of under both keys: Tenant A, left with none, is gone,
        // and the spare is the first under Tenant B
        await page.waitForFunction(() => document.querySelectorAll("#userBinds .user-unbind").length === 1);
        assert.deepEqual(users.unbinds, [{ key: "k2", provider: "codex", user: "7", seat: "codex@a@x.com" }]);
        assert.equal(await text(mchips.nth(0).locator(".name")), "b@x.com");
        assert((await text(mchips.nth(0))).startsWith(`b@x.com (${w.first}`), "the spare is its first");
        assert((await text(userRows.nth(0).locator(".sub").last())).startsWith(`ChatGPT · Tenant B · ${w.tierFree}`), "one key left, its tier once");
        // its last account, one key left: no key said
        await held.nth(0).locator(".user-unbind").click();
        await dialog.waitFor();
        assert.equal(await text(dialog.locator("p")), w.unbindOnly);
        await dialog.locator(".bar button").first().click();
        await dialog.waitFor({ state: "detached" });
        users.all = [merged];
        await page.reload();
        await page.waitForFunction(() => document.querySelectorAll("#userBinds .user-unbind").length === 2);
        const mover = await page.locator("#view-gateway").evaluate((v) => {
          const r = v.getBoundingClientRect();
          return [...v.querySelectorAll("#userBindsBlock *")].filter((e) => e.getBoundingClientRect().right > r.right + 1).map((e) => e.className || e.tagName);
        });
        assert.deepEqual(mover, [], "nothing of a user with two keys runs past the page");
        users.all = everyone;

        // bound by session: said, the bindings shown as they are, read-only
        users.mode = "session";
        await page.reload();
        await page.locator("#userBinds .user-bind").first().waitFor();
        assert((await text(page.locator("#userBindsMode"))).startsWith(w.off), "by session, binding by user is said off");
        assert.equal(await userRows.count(), 6, "the bindings are kept");
        assert.equal(await accountRows.count(), 7);
        assert.deepEqual(await block.locator("button").evaluateAll((bs) => bs.filter((b) => !b.classList.contains("copy")).length), 0, "nothing to change them with");
        // by user, its tiers not known (user-tiers.json unread): said so,
        // and a user is said only the tier its request named
        users.mode = "user";
        users.tiers = undefined;
        await page.reload();
        await page.locator("#userBinds .user-bind").first().waitFor();
        assert((await text(page.locator("#userBindsMode"))).startsWith(w.tiersUnknown + " "), "tiers unknown, the idle still said");
        assert((await text(userRows.nth(0))).includes(w.tierPro));
        assert(!(await text(userRows.nth(1))).includes(w.tierFree), "no default said while the tiers are unknown");
        // a serving magpie that doesn't say it lets idle users go: not claimed
        users.tiers = tiers;
        users.idleHours = undefined;
        await page.reload();
        await page.locator("#userBinds .user-bind").first().waitFor();
        assert.equal(await text(page.locator("#userBindsMode")), w.byUserNoIdle, "no idle claimed for a magpie that doesn't say");
        users.idleHours = 60;
        // a provider with shares of its own (Settings › Growth policy) is
        // said with each tier it names, in the tiers' order, after the
        // file's; one tier to an account once the serving magpie says so;
        // shares that can't be read said so (T-246)
        users.providerShares = [{ provider: "codex", providerName: "ChatGPT", shares: { team: 1, free: 10 } }];
        users.oneTier = true;
        await page.reload();
        await page.locator("#userBinds .user-bind").first().waitFor();
        const idle = w.byUser.slice(w.byUserNoIdle.length).trim();
        assert.equal(await text(page.locator("#userBindsMode")), `${w.byUserNoIdle} ${w.shares} ${w.oneTier} ${idle}`);
        users.providerShares = undefined;
        // shares by the account's plan type (T-364): said with each plan
        // and its tiers' shares, in the tiers' order
        users.planShares = [{ provider: "codex", providerName: "ChatGPT", plans: { pro: { free: 1 } } }];
        await page.reload();
        await page.locator("#userBinds .user-bind").first().waitFor();
        assert.equal(await text(page.locator("#userBindsMode")), `${w.byUserNoIdle} ${w.planShares} ${w.oneTier} ${idle}`);
        users.planShares = undefined;
        users.sharesUnknown = true;
        await page.reload();
        await page.locator("#userBinds .user-bind").first().waitFor();
        assert.equal(await text(page.locator("#userBindsMode")), `${w.byUserNoIdle} ${w.sharesUnknown} ${w.oneTier} ${idle}`);
        users.sharesUnknown = undefined;
        users.oneTier = undefined;
        // an older magpie that doesn't say how it binds: nothing said
        users.mode = undefined;
        await page.reload();
        await page.locator("#userBinds .user-bind").first().waitFor();
        assert(await page.locator("#userBindsMode").evaluate((m) => m.hidden));

        // a file that doesn't read is said, not shown as nobody
        users.error = true;
        await page.reload();
        await page.locator("#userBinds .none").waitFor();
        assert(!(await block.evaluate((b) => b.hidden)), "an unreadable file shows the section");
        assert.match(await page.locator("#userBinds .none").textContent(), new RegExp(w.unread), "said in the reader's language");
        assert.deepEqual(errors, []);
      });
    }
  }
}
