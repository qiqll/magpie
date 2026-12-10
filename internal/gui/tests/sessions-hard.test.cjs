// Run with Node's test runner and Playwright on the module path; see README.md.
// Settings › Growth policy's hard cap on conversations at once (T-346): a
// number every subscription account runs at most, empty for none (the
// placeholder a dash). One typed is saved at once (settings/sessions-hard),
// an emptied one saves null, and one out of 1 to 100 is said in the page's
// language and not sent. Every language, at a narrow and a wide window; no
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
// until waits for what the faked API was sent, a state, not a time
const until = async (ok) => { for (let i = 0; !ok(); i++) { if (i > 500) throw new Error("never came"); await new Promise((r) => setTimeout(r, 10)); } };

const BUILTINS = [
  { id: "standard", name: "Standard", kind: "ramp", start: 50, days: 14, countDays: "used", builtin: true },
  { id: "off", name: "Off", kind: "off", builtin: true },
];

function server(lang, seen) {
  let cur = {
    theme: "light", lang, tray: "panel", currency: "usd", textSize: 100, proxy: "", version: "test", dir: "/test",
    lanURLs: [], redactWords: [], visionModels: [], imageGenModels: [],
    fx: { rate: 7.2, at: new Date().toISOString(), stale: false }, proxies: [], growthPolicyList: BUILTINS, growthInEffect: "standard",
    sessionsHard: 3, sessionsHardFewest: 1, sessionsHardMost: 100,
  };
  return async (route) => {
    const req = route.request(), url = new URL(req.url());
    const json = (data) => route.fulfill({ json: data });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"${lang}",theme:"light",web:true};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json({ agents: [], profiles: [], settings: { lang, theme: "light" }, fx: cur.fx });
    if (url.pathname === "/api/settings/sessions-hard") {
      const b = req.postDataJSON();
      seen.posts.push(["settings", b]);
      cur = { ...cur, sessionsHard: b.cap ?? undefined };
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
      test(`${engine} ${lang} ${width}: an account's conversations at once are capped in Settings`, async (t) => {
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
        const row = page.locator("#growthList .growth-sessions-hard");
        await row.waitFor();
        assert.equal((await row.locator(".name").textContent()).trim(), x("Conversations at once on each account (hard)"));
        const field = row.locator(".growth-sessions-hard-n");
        assert.equal(await field.inputValue(), "3");
        const past = await page.evaluate(() => Math.max(...[...document.querySelectorAll("#growthList .growth-sessions-hard, #growthList .growth-sessions-hard *")].map((e) => e.getBoundingClientRect().right)) - document.documentElement.clientWidth);
        assert.ok(past <= 0.5, `the row reaches ${past}px past the window`);
        // a number typed is saved at once
        await field.fill("5");
        await field.press("Enter");
        await until(() => seen.posts.length === 1);
        assert.deepEqual(seen.posts[0], ["settings", { cap: 5 }]);
        await page.waitForFunction((said) => document.querySelector("#status.ok")?.textContent === said, x("Saved"));
        // one out of range is said, not sent, and the field put back
        await field.fill("0");
        await field.press("Enter");
        await page.waitForFunction(() => document.querySelector("#status.err"));
        assert.equal((await page.locator("#status").textContent()).trim(), x("Conversations at once are 1 to 100, or none"));
        assert.equal(await field.inputValue(), "5");
        assert.equal(seen.posts.length, 1);
        // emptied, no limit again
        await field.fill("");
        await field.press("Enter");
        await until(() => seen.posts.length === 2);
        assert.deepEqual(seen.posts[1], ["settings", { cap: null }]);
        assert.deepEqual(errors, []);
      });
    }
  }
}
