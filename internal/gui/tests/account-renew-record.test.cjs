// Run with Node's test runner and Playwright on the module path; see README.md.
// T-363: the provider editor's account row has a pill for the plan type
// the user set and the renewal they recorded — renewed, not renewed or
// expired, and when — and the form it opens sets all of them: the plan
// (provider/accountplan), the account's renewal (provider/accountrenewal)
// and the renewal of the IP its requests leave from (/api/ips). What was
// typed is posted once and read back from the server's answer; nothing
// changed posts nothing. The API is faked here; no backend.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");
const { strings } = require("./strings.cjs");

const assets = path.resolve(__dirname, "../assets");
const { I18N } = strings();
const LANGS = ["en", "zh", "zh-TW", "ja", "de"];
const tr = (lang, s, args = {}) => Object.entries(args).reduce((a, [k, v]) => a.replaceAll(`{${k}}`, v), lang === "en" ? s : I18N[lang]?.[s] ?? s);
const ME = "me@example.com", PROXY = "http://1.2.3.4:8080";

function serve(lang, seen) {
  const settings = { lang, theme: "light", tray: "panel", currency: "usd", proxies: [] };
  const providersOf = () => ({
    providers: [{
      id: "codex", name: "ChatGPT", icon: "openai", chat: "", responses: "", anthropic: "", catalog: "",
      models: [{ id: "gpt-5", name: "", on: true }], agents: [], fallback: [], headers: {}, keyList: [], proxy: "",
      account: { agent: "codex", agentName: "Codex", user: ME, plan: "plus", logins: [{ user: ME, plan: "plus", active: true, on: true }] },
      accountProxies: { [ME]: PROXY },
      ...(seen.plan ? { accountPlans: { [ME]: seen.plan } } : {}),
      ...(seen.renew ? { accountRenewals: { [ME]: seen.renew } } : {}),
    }],
    presets: [], excluded: [], gateway: { running: true, window: true },
  });
  const ipsOf = () => [{ ip: "203.0.113.7", name: "Tokyo", proxies: [PROXY], ...(seen.ipRenew ? { renew: seen.ipRenew } : {}) }];
  return async (route) => {
    const req = route.request(), url = new URL(req.url());
    const json = (data, status = 200) => route.fulfill({ json: data, status });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:${JSON.stringify(lang)},theme:"light",web:true};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json({ agents: [], profiles: [], settings, sharePlans: { codex: ["plus", "pro", "team"] } });
    if (url.pathname === "/api/settings") return json(settings);
    if (url.pathname === "/api/providers") return json(providersOf());
    if (url.pathname === "/api/usage/quotas") return json([]);
    if (url.pathname === "/api/usage") return json({ accounts: [] });
    if (url.pathname === "/api/accounts/keys") return json({ keys: [] });
    if (url.pathname === "/api/auth-holds") return json({ holds: [], hours: 12 });
    if (url.pathname === "/api/plugins") return json({ plugins: [] });
    if (url.pathname === "/api/groups") return json({ groups: [], models: [] });
    if (url.pathname === "/api/login/usage") return json({});
    if (url.pathname === "/api/ips" && req.method() === "GET") return json({ ips: ipsOf(), rev: seen.rev });
    if (url.pathname === "/api/ips" && req.method() === "POST") {
      const body = req.postDataJSON();
      seen.ipPosts.push(body);
      if (body.rev !== seen.rev) return json({ error: "the IPs were changed elsewhere since they were read" }, 409);
      seen.ipRenew = body.ips[0].renew ? { ...body.ips[0].renew, ...(body.ips[0].renew.at ? { at: body.ips[0].renew.at.replace(".000Z", "Z") } : {}) } : null;
      seen.rev = "r" + (seen.ipPosts.length + 1);
      return json({ ips: ipsOf(), rev: seen.rev });
    }
    if (url.pathname === "/api/provider/accountplan" && req.method() === "POST") {
      const body = req.postDataJSON();
      seen.posts.push(body);
      seen.plan = body.plan || "";
      return json(providersOf());
    }
    if (url.pathname === "/api/provider/accountrenewal" && req.method() === "POST") {
      const body = req.postDataJSON();
      seen.posts.push(body);
      seen.renew = body.state || body.at ? { ...(body.state ? { state: body.state } : {}), ...(body.at ? { at: body.at.replace(".000Z", "Z") } : {}) } : null;
      return json(providersOf());
    }
    if (url.pathname.startsWith("/api/")) return json({});
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    try { await route.fulfill({ body: await fs.readFile(file), contentType }); } catch { await route.fulfill({ status: 404, body: "" }); }
  };
}

for (const engine of (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"])) {
  for (const lang of LANGS) {
    const x = (s, a) => tr(lang, s, a);
    test(`${engine} ${lang}: an account's plan, its renewal and its IP's are set on its row`, async (t) => {
      const seen = { posts: [], ipPosts: [], plan: "", renew: null, ipRenew: null, rev: "r1" };
      const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
      t.after(() => browser.close());
      const width = 760;
      const page = await (await browser.newContext({ viewport: { width, height: 900 }, reducedMotion: "reduce", timezoneId: "Asia/Shanghai" })).newPage();
      page.setDefaultTimeout(5000);
      page.setDefaultNavigationTimeout(60000);
      const errors = [];
      page.on("pageerror", (e) => errors.push(e.message));
      await page.route("**/*", serve(lang, seen));
      await page.goto("http://magpie.test/?view=providers");
      await page.locator(".row.provider", { hasText: "ChatGPT" }).first().click();
      const row = page.locator(`.editor .accts .acc[data-account-id="${ME}"]`);
      await row.waitFor();
      const pill = row.locator(".acc-renew");
      await pill.waitFor();
      assert.equal((await pill.textContent()).trim(), x("Plan & renewal"));

      await pill.click();
      const form = page.locator(".acct-renew");
      await form.waitFor();
      const plan = form.locator(".acct-renew-plan");
      assert.equal(await plan.inputValue(), "");
      assert.equal(await plan.getAttribute("placeholder"), "plus");
      // the provider's plans are offered
      assert.deepEqual(await form.locator("datalist option").evaluateAll((os) => os.map((o) => o.value)), ["plus", "pro", "team"]);
      const state = form.locator(".acct-renew-state");
      assert.equal((await state.textContent()).trim(), x("Not told"));
      const pickState = async (btn, name) => {
        await btn.click();
        const exact = new RegExp("^" + name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + "$");
        await page.locator(".proto-menu .pm-item", { has: page.locator(".pm-name", { hasText: exact }) }).click();
      };
      await state.click();
      await page.locator(".proto-menu .pm-item").first().waitFor();
      assert.deepEqual(await page.locator(".proto-menu .pm-item .pm-name").allTextContents(), ["Not told", "Renewed", "Not renewed", "Expired"].map((v) => x(v)));
      await page.keyboard.press("Escape");

      // the IP its proxy goes out through is read and offered too
      const ip = form.locator(".acct-renew-ip[data-ip]");
      await ip.waitFor();
      assert.equal(await ip.getAttribute("data-ip"), "203.0.113.7");

      await plan.fill("Pro Team");
      await pickState(state, x("Renewed"));
      await form.locator(".acct-renew-at").fill("2026-12-01T10:30");
      await pickState(ip.locator(".acct-renew-ip-state"), x("Not renewed"));
      await ip.locator(".acct-renew-ip-at").fill("2026-12-02T09:00");
      await form.locator(".acct-renew-save").click();
      await page.waitForFunction(() => !document.querySelector(".acct-renew"));

      // the plan and the account's renewal, each posted once; the IP's list kept with its renewal
      assert.deepEqual(seen.posts, [
        { id: "codex", account: ME, plan: "Pro Team" },
        { id: "codex", account: ME, state: "renewed", at: "2026-12-01T02:30:00.000Z" },
      ]);
      assert.equal(seen.ipPosts.length, 1);
      assert.deepEqual(seen.ipPosts[0].ips, [{ ip: "203.0.113.7", name: "Tokyo", proxies: [PROXY], renew: { state: "unrenewed", at: "2026-12-02T01:00:00.000Z" } }]);

      // read back from the server's answer: the row's plan and its pill
      assert.match(await row.locator(".plan").textContent(), /Pro Team/);
      assert.match(await pill.textContent(), new RegExp("^" + x("Renewed")));
      assert.match(await pill.textContent(), /2026/);

      // reopened, its values are the server's again; clearing takes both off
      await row.locator(".acc-renew").click();
      const again = page.locator(".acct-renew");
      await again.waitFor();
      assert.equal(await again.locator(".acct-renew-plan").inputValue(), "Pro Team");
      assert.equal((await again.locator(".acct-renew-state").textContent()).trim(), x("Renewed"));
      assert.equal(await again.locator(".acct-renew-at").inputValue(), "2026-12-01T10:30");
      // a Save that leaves everything as it was posts nothing, and writes
      // no IP list: the server's time has no seconds of the client's
      const posts = seen.posts.length, ipPosts = seen.ipPosts.length;
      await again.locator(".acct-renew-save").click();
      await page.waitForFunction(() => !document.querySelector(".acct-renew"));
      assert.equal(seen.posts.length, posts, "a save that changed nothing posted");
      assert.equal(seen.ipPosts.length, ipPosts, "a save that changed nothing wrote the IP list");
      // reopened, clearing takes both off
      await row.locator(".acc-renew").click();
      const again2 = page.locator(".acct-renew");
      await again2.waitFor();
      await pickState(again2.locator(".acct-renew-state"), x("Not told"));
      await again2.locator(".acct-renew-at").fill("");
      await again2.locator(".acct-renew-save").click();
      await page.waitForFunction(() => !document.querySelector(".acct-renew"));
      assert.deepEqual(seen.posts.at(-1), { id: "codex", account: ME, state: "", at: "" });
      assert.equal(seen.renew, null);
      assert.equal(seen.ipPosts.length, 1, "nothing of the IP changed, so it isn't posted again");
      assert.deepEqual(errors, []);

      // Models › Accounts shows the plan the user set before its agent's
      await page.goto("http://magpie.test/?view=accounts");
      await page.locator(`#acxList .row.acx[data-user="${ME}"]`).waitFor();
      assert.match(await page.locator(`#acxList .row.acx[data-user="${ME}"] .sub`).textContent(), /Pro Team/);
      assert.deepEqual(errors, []);
    });
  }
}
