// Run with Node's test runner and Playwright on the module path; see README.md.
// Settings › Growth policy's compression of a conversation an account never
// answered (T-358): Off sends every request as before; On has an API key
// model summarize the history first, the model picked from the API key
// providers' own. Each change is saved at once (settings/compress-foreign),
// its model with it. Every language, at a narrow and a wide window; no
// backend, the API is faked here.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");
const { strings } = require("./strings.cjs");
const { watchSettingsReads, settingsDrawn } = require("./reader.cjs");

const assets = path.resolve(__dirname, "../assets");
const { I18N } = strings();
const LANGS = ["en", "zh", "zh-TW", "ja", "de"];
const tr = (lang, s, args = {}) => Object.entries(args).reduce((a, [k, v]) => a.replaceAll(`{${k}}`, v), lang === "en" ? s : I18N[lang]?.[s] ?? s);
const until = async (ok) => { for (let i = 0; !ok(); i++) { if (i > 500) throw new Error("never came"); await new Promise((r) => setTimeout(r, 10)); } };

const BUILTINS = [
  { id: "standard", name: "Standard", kind: "ramp", start: 50, days: 14, countDays: "used", builtin: true },
  { id: "off", name: "Off", kind: "off", builtin: true },
];
const CHOICES = [
  { id: "probe/cheap", name: "cheap", provider: "probe", providerName: "Probe" },
  { id: "probe/big", name: "big", provider: "probe", providerName: "Probe" },
];

function server(lang, seen) {
  let cur = {
    theme: "light", lang, tray: "panel", currency: "usd", textSize: 100, proxy: "", version: "test", dir: "/test",
    lanURLs: [], redactWords: [], visionModels: [], imageGenModels: [],
    fx: { rate: 7.2, at: new Date().toISOString(), stale: false }, proxies: [], growthPolicyList: BUILTINS, growthInEffect: "standard",
    newAccountWarmupHours: 24, newAccountWarmupFewest: 1, newAccountWarmupMost: 720,
    compressForeign: false, compressModel: "", compressChoices: CHOICES,
  };
  return async (route) => {
    const req = route.request(), url = new URL(req.url());
    const json = (data) => route.fulfill({ json: data });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"${lang}",theme:"light",web:true};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json({ agents: [], profiles: [], settings: { lang, theme: "light" }, fx: cur.fx });
    if (url.pathname === "/api/settings/compress-foreign") {
      const b = req.postDataJSON();
      seen.posts.push(["settings", b]);
      cur = { ...cur, compressForeign: !!b.on, compressModel: b.model || "", ...("from" in b ? { compressFrom: b.from } : {}) };
      return json(cur);
    }
    if (url.pathname === "/api/settings") return json(cur);
    if (url.pathname === "/api/providers") return json({ providers: [], presets: [], excluded: [], gateway: { running: true, window: true } });
    if (url.pathname === "/api/growth/preview") return json({ points: [{ day: 0, fiveHours: 50, week: 50 }], accounts: [] });
    if (url.pathname === "/api/usage/quotas" || url.pathname === "/api/usage" || url.pathname === "/api/accounts/keys") return json({});
    if (url.pathname.startsWith("/api/")) return json({});
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    const body = await fs.readFile(file).catch(() => null);
    return body ? route.fulfill({ body, contentType }) : route.fulfill({ status: 404, body: "" });
  };
}

for (const engine of (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"])) {
  for (const lang of LANGS) {
    const x = (s, a) => tr(lang, s, a);
    for (const width of [420, 1000]) {
      test(`${engine} ${lang} ${width}: a foreign conversation's compression is set in Settings`, async (t) => {
        const seen = { posts: [] };
        const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
        t.after(() => browser.close());
        const page = await (await browser.newContext({ viewport: { width, height: 900 }, reducedMotion: "reduce" })).newPage();
        page.setDefaultTimeout(5000);
        page.setDefaultNavigationTimeout(60000);
        const errors = [];
        page.on("pageerror", (e) => errors.push(e.message));
        await page.route("**/*", server(lang, seen));
        await watchSettingsReads(page);

        await page.goto("http://magpie.test/?view=settings&tab=growth");
        await settingsDrawn(page);
        const row = page.locator("#growthList .growth-compress");
        await row.waitFor();
        assert.equal((await row.locator(".name").textContent()).trim(), x("Compress conversations that began elsewhere"));
        const past = await page.evaluate(() => Math.max(...[...document.querySelectorAll("#growthList .growth-compress, #growthList .growth-compress *")].map((e) => e.getBoundingClientRect().right)) - document.documentElement.clientWidth);
        assert.ok(past <= 0.5, `the row reaches ${past}px past the window`);

        // the tokens it starts at (T-359): empty for 100K, any whole number
        // taken and saved with the switch and its model as they are now
        const from = row.locator("input.growth-compress-from");
        assert.equal(await from.inputValue(), "");
        assert.equal(await from.getAttribute("placeholder"), "100000");
        assert.equal((await from.getAttribute("aria-label")).trim(), x("Tokens a conversation is compressed from"));
        // the three sizes it offers, any whole number still taken
        assert.deepEqual(await page.evaluate(() => [...document.querySelectorAll("#growth-compress-sizes option")].map((o) => o.value)), ["50000", "100000", "150000"]);

        // 0 is said and put back, nothing sent
        await from.fill("0");
        await from.press("Tab");
        await page.waitForFunction((said) => document.querySelector("#status.err")?.textContent === said, x("The compression starts at a whole number of tokens above 0, or empty for 100K"));
        assert.equal(await from.inputValue(), "");
        assert.equal(seen.posts.length, 0);

        // Off is the start: on picked, it is saved at once, no model yet
        const off = row.locator(".segs .opt[data-seg=off]");
        const on = row.locator(".segs .opt[data-seg=on]");
        assert.equal(await off.getAttribute("aria-pressed"), "true");
        await on.click();
        await until(() => seen.posts.length === 1);
        assert.deepEqual(seen.posts[0], ["settings", { on: true, model: "", from: null }]);
        await page.waitForFunction((said) => document.querySelector("#status.ok")?.textContent === said, x("Saved"));
        assert.equal(await on.getAttribute("aria-pressed"), "true");

        // a model picked is saved with it
        const sel = row.locator("select.growth-compress-model");
        assert.equal((await sel.locator("option").first().textContent()).trim(), x("Automatic · the cheapest API key model"));
        await sel.selectOption("probe/cheap");
        await until(() => seen.posts.length === 2);
        assert.deepEqual(seen.posts[1], ["settings", { on: true, model: "probe/cheap", from: null }]);

        // a whole number of tokens is saved with the switch and the model
        // as they are now
        await from.fill("60000");
        await from.press("Tab");
        await until(() => seen.posts.length === 3);
        assert.deepEqual(seen.posts[2], ["settings", { on: true, model: "probe/cheap", from: 60000 }]);
        await page.waitForFunction((said) => document.querySelector("#status.ok")?.textContent === said, x("Saved"));

        // off again: saved off, its model kept
        await off.click();
        await until(() => seen.posts.length === 4);
        assert.deepEqual(seen.posts[3], ["settings", { on: false, model: "probe/cheap", from: 60000 }]);
        assert.deepEqual(errors, []);
      });
    }
  }
}
