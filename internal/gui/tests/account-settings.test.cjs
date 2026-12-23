// Run with Node's test runner and Playwright on the module path; see README.md.
// An account's settings (⋯ on its row in Providers): a Codex account's
// switch for leaving Codex's instructions out (noInject, sent with
// provider/accountnoinject, on the row when on and under ⋯ when off), and
// the proxy it goes through (Provider's proxy | Direct | Custom | Saved),
// saved with the editor's Save in accountProxies, and refused when Custom
// has no address. English and Chinese.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { TEST_MS, launch, newPage } = require("./browser.cjs");
const { strings } = require("./strings.cjs");

const assets = path.resolve(__dirname, "../assets");
const codex = {
  id: "codex", name: "Codex", icon: "codex-color", chat: "", responses: "", anthropic: "", catalog: "",
  models: [{ id: "gpt-6", name: "GPT-6", on: true }], agents: [], fallback: [], headers: {}, keyList: [],
  account: {
    agent: "codex", agentName: "Codex", user: "me@example.com", plan: "PLUS",
    logins: [
      { user: "spare@example.com", plan: "PLUS", on: true },
      { user: "me@example.com", plan: "PLUS", active: true, on: true },
      { user: "Third@Example.com", plan: "PRO", on: true },
    ],
  },
  proxy: "http://10.0.0.2:7890",
  accountProxies: { "me@example.com": "socks5://10.0.0.5:1080", "spare@example.com": "direct" },
  accountNoInject: { "spare@example.com": true },
};

function serve(lang, posts) {
  const providers = { providers: [codex], presets: [], excluded: [], gateway: { running: true, window: true } };
  const state = { agents: [], profiles: [], settings: { lang, theme: "light", proxies: [] } };
  return async (route) => {
    const url = new URL(route.request().url());
    const json = (data) => route.fulfill({ json: data });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"${lang}",theme:"light",web:true};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json(state);
    if (url.pathname === "/api/settings") return json(state.settings);
    if (url.pathname === "/api/providers") return json(providers);
    if (url.pathname === "/api/groups") return json({ groups: [] });
    if (url.pathname.startsWith("/api/provider/") && route.request().method() === "POST") {
      const body = route.request().postDataJSON();
      posts.push({ action: url.pathname.slice("/api/provider/".length), body });
      // an account action answers the list as it is now
      if (url.pathname.endsWith("/accountnoinject") && body.noInject) {
        providers.providers[0] = { ...codex, accountNoInject: { ...(codex.accountNoInject || {}), [String(body.account).toLowerCase()]: true } };
      }
      return json(providers);
    }
    if (url.pathname.startsWith("/api/")) return json({});
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    await route.fulfill({ body: await fs.readFile(file), contentType });
  };
}

const { I18N } = strings();
const LANGS = ["en", "zh", "zh-TW", "ja", "de"];
const tr = (lang, s, args = {}) => Object.entries(args).reduce((a, [k, v]) => a.replaceAll(`{${k}}`, v), lang === "en" ? s : I18N[lang]?.[s] ?? s);
// the new account settings (its proxy line, the switch) stay within the
// window; the account rows' own overflow at 380px in German is pre-existing
const wider = (page) => page.evaluate(() => {
  const sel = ".acct-own-proxy, .acct-own-proxy *, .acc-noinject, .acc-noinject *";
  return Math.max(0, ...[...document.querySelectorAll(sel)].filter((e) => e.offsetParent).map((e) => e.getBoundingClientRect().right)) - document.documentElement.clientWidth;
});

for (const engine of (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"])) {
  for (const lang of LANGS) {
    for (const width of [900, 380]) {
    const w = {
      prov: tr(lang, "Provider's proxy"), direct: tr(lang, "Direct"), custom: tr(lang, "Custom"), save: tr(lang, "Save"),
      noinject: tr(lang, "Don't add Codex's instructions"),
      missing: tr(lang, "Proxy of {user}: type its address, like http://127.0.0.1:7890", { user: "Third@Example.com" }),
    };
    test(`${engine} ${lang} ${width}: an account's settings set its proxy and Codex's instructions left out`, { timeout: TEST_MS }, async (t) => {
      const browser = await launch(engine);
      t.after(() => browser.close());
      const page = await newPage(browser, engine, { viewport: { width, height: 760 }, reducedMotion: "reduce" });
      page.setDefaultTimeout(5000);
      page.setDefaultNavigationTimeout(60000);
      const errors = [];
      page.on("pageerror", (e) => errors.push(e.message));
      const posts = [];
      await page.route("**/*", serve(lang, posts));
      await page.goto("http://magpie.test/?view=providers");
      await page.locator(".row.provider", { hasText: "Codex" }).first().click();
      await page.locator(".editor .acct-proxy").first().waitFor();

      const row = (user) => page.locator(`.editor .acc[data-account-id="${user}"]`);
      const own = (user) => page.locator(`.editor .acct-own-proxy[data-user="${user}"]`);
      const mode = (user) => own(user).locator(".proxy-mode .opt.on").textContent();
      const addr = (user) => own(user).locator(".proxy-url");
      const more = (user) => row(user).locator("button.acc-more");

      // ⋯ opens the account's settings; the proxy line opens as the account's is
      await more("me@example.com").click();
      await own("me@example.com").waitFor({ state: "visible" });
      assert.equal(await mode("me@example.com"), w.custom);
      assert.equal(await addr("me@example.com").inputValue(), "socks5://10.0.0.5:1080");
      assert(await addr("me@example.com").isVisible());
      assert.equal(await mode("spare@example.com"), w.direct);
      assert(await addr("spare@example.com").isHidden());
      assert.equal(await mode("Third@Example.com"), w.prov);
      assert(await addr("Third@Example.com").isHidden());

      // Custom for the third with nothing typed is refused, nothing posted
      await more("Third@Example.com").click();
      await own("Third@Example.com").locator(".proxy-mode .opt", { hasText: w.custom }).click();
      const n = posts.length;
      await page.locator(".editor .bar").getByRole("button", { name: w.save, exact: true }).click();
      await page.locator(".editor .editor-error").waitFor();
      assert.equal(await page.locator(".editor .editor-error").textContent(), w.missing);
      assert.equal(posts.length, n);
      assert(await own("Third@Example.com").locator(".proxy-url").evaluate((e) => e === document.activeElement), "its address in ⋯ is focused");
      await page.locator(`.editor .acct-own-proxy[data-user="Third@Example.com"] .proxy-url`).fill("http://10.0.0.7:3128");
      const saveBtn = page.locator(".editor .bar").getByRole("button", { name: w.save, exact: true });
      await saveBtn.click();
      for (let i = 0; i < 50 && posts.length === n; i++) await page.waitForTimeout(50);
      const saved = posts.at(-1);
      assert.equal(saved.action, "save");
      assert.equal(saved.body.id, "codex");
      assert.deepEqual(saved.body.accountProxies, {
        "me@example.com": "socks5://10.0.0.5:1080", "spare@example.com": "direct", "third@example.com": "http://10.0.0.7:3128",
      });

      // an account whose requests go without Codex's instructions: under ⋯,
      // ticked for the one set so, unticked otherwise
      await page.locator(".row.provider", { hasText: "Codex" }).first().click();
      await page.locator(".editor .acct-proxy").first().waitFor();
      assert.equal(await row("spare@example.com").locator(".acc-tools .acc-noinject").count(), 1);
      assert.equal(await row("spare@example.com").locator(".acc-line .acc-noinject").count(), 0, "never on the row's line");
      // ⋯ stays open across the editor's redraw (accountToolsOpen): the
      // tick is in sight under it
      const sw = row("me@example.com").locator(".acc-tools .acc-noinject");
      await sw.waitFor({ state: "visible" });
      assert.equal(await sw.locator("input").isChecked(), false);
      assert.equal((await sw.textContent()).trim(), w.noinject);
      // ⋯ kept open through the switch's own action: a posted list of providers
      // the switch says why in its title, in the reader's language
      const tip = await sw.getAttribute("title");
      const enTip = "Requests on this account go without the Codex instructions magpie adds (about 4K input tokens a request); the client's own instructions and input stay as sent. Off, the model's Codex instructions are added as Codex CLI sends them.";
      assert(tip === (lang === "en" ? enTip : tr(lang, enTip)), "title in the reader's language: " + tip);
      const before = posts.length;
      await sw.click();
      for (let i = 0; i < 50 && posts.length === before; i++) await page.waitForTimeout(50);
      assert.deepEqual(posts.at(-1), { action: "accountnoinject", body: { id: "codex", account: "me@example.com", noInject: true } });
      // off again: the same action with false
      const sw2 = row("me@example.com").locator(".acc-tools .acc-noinject");
      await sw2.locator("input").waitFor({ state: "attached" });
      assert.equal(await sw2.locator("input").isChecked(), true);
      const before2 = posts.length;
      await sw2.click();
      for (let i = 0; i < 50 && posts.length === before2; i++) await page.waitForTimeout(50);
      assert.deepEqual(posts.at(-1), { action: "accountnoinject", body: { id: "codex", account: "me@example.com", noInject: false } });
      assert.ok(await wider(page) <= 0.5, `the new settings reach ${await wider(page)}px past the window`);
      assert.deepEqual(errors, []);
    });
    }
  }
}
