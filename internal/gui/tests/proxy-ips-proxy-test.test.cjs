// Run with Node's test runner and Playwright on the module path; see README.md.
// Each proxy of an IP's form has a Test (需求方): it asks Cloudflare
// through that proxy (POST /api/proxy/check with the proxy's address), says
// what it found on its chip — the exit IP, its region and latency — or why
// it failed, and a failure is red. What it found stays on the chip across
// the form's redraws. Every language, Chromium and WebKit, wide and narrow;
// no backend, the API is faked here.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { TEST_MS, launch, newPage } = require("./browser.cjs");
const { strings } = require("./strings.cjs");

const assets = path.resolve(__dirname, "../assets");
const { I18N } = strings();
const LANGS = ["en", "zh", "zh-TW", "ja", "de"];
const tr = (lang, s, args = {}) => Object.entries(args).reduce((a, [k, v]) => a.replaceAll(`{${k}}`, v), lang === "en" ? s : I18N[lang]?.[s] ?? s);
const PX1 = "http://me:pw@proxy-a.example:3128";
const PX2 = "http://proxy-b.example:8080";

function serve(lang, seen) {
  const settings = { lang, theme: "light", tray: "panel", currency: "usd", textSize: 100, proxy: "", version: "test", dir: "/test", lanURLs: [], fx: { rate: 7.2, at: new Date().toISOString(), stale: false }, proxies: [] };
  return async (route) => {
    const req = route.request(), url = new URL(req.url());
    const json = (data, status = 200) => route.fulfill({ status, json: data });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"${lang}",theme:"light",web:false};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json({ agents: [], profiles: [], settings, fx: settings.fx });
    if (url.pathname === "/api/settings") return json(settings);
    if (url.pathname === "/api/ips") return json({ ips: seen.ips, rev: "r1", days: 30, warnDays: 5 });
    if (url.pathname === "/api/proxy/check") {
      const asked = req.postDataJSON();
      seen.checks.push(asked);
      if (asked.proxy === PX1) return json({ source: "saved", through: { ip: "198.51.100.42", loc: "JP", ms: 80 }, direct: { ip: "192.0.2.1" } });
      return json({ source: "saved", through: { error: "dial tcp: i/o timeout" }, direct: { ip: "192.0.2.1" } });
    }
    if (url.pathname === "/api/providers") return json({ providers: [], presets: [], excluded: [], gateway: { running: true, window: true } });
    if (url.pathname === "/api/plugins") return json({ plugins: [] });
    if (url.pathname.startsWith("/api/")) return json({});
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    const body = await fs.readFile(file).catch(() => null);
    return body ? route.fulfill({ body, contentType }) : route.fulfill({ status: 404, body: "" });
  };
}
const wider = (page) => page.evaluate(() => Math.max(0, ...[...document.querySelectorAll("#view-ips *")].filter((e) => e.offsetParent).map((e) => e.getBoundingClientRect().right)) - document.documentElement.clientWidth);

for (const engine of (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"])) {
  for (const lang of LANGS) {
    const x = (s, a) => tr(lang, s, a);
    for (const width of [1000, 380]) {
      test(`${engine} ${lang} ${width}: each proxy of an IP's form can be tested and says where it left from`, { timeout: TEST_MS }, async (t) => {
        const seen = { checks: [], ips: [{ ip: "203.0.113.7", name: "Osaka", proxies: [PX1, PX2] }] };
        const browser = await launch(engine);
        t.after(() => browser.close());
        const page = await newPage(browser, engine, { viewport: { width, height: 800 }, reducedMotion: "reduce" });
        page.setDefaultTimeout(5000);
        page.setDefaultNavigationTimeout(60000);
        const errors = [];
        page.on("pageerror", (e) => errors.push(e.message));
        await page.route("**/*", serve(lang, seen));
        await page.goto("http://magpie.test/?view=ips");
        await page.waitForFunction(() => document.querySelectorAll("#ipsList .ips-row").length === 1, null, { timeout: 30000 });
        await page.locator("#ipsList .ips-edit").click();
        const chips = page.locator("#ipsList .ips-proxy");
        await chips.first().waitFor();
        assert.equal(await chips.count(), 2);
        // nothing tested yet: each chip has its Test and says nothing
        assert.equal((await chips.first().locator(".ips-proxy-test").textContent()).trim(), x("Test"));
        assert.equal(await chips.first().locator(".ips-proxy-said").isVisible(), false);

        await chips.first().locator(".ips-proxy-test").click();
        await chips.first().locator(".ips-proxy-said").waitFor({ state: "visible" });
        assert.deepEqual(seen.checks, [{ proxy: PX1 }]);
        // the expected text, built the way the page builds it (the region in the reader's language)
        const region = await page.evaluate((l) => new Intl.DisplayNames([l], { type: "region" }).of("JP"), lang === "zh" ? "zh-CN" : lang);
        assert.equal((await chips.first().locator(".ips-proxy-said").textContent()).trim(), ["198.51.100.42", region, x("Reachable, {ms} ms", { ms: 80 })].filter(Boolean).join(" · "));
        assert.equal(await chips.first().locator(".ips-proxy-said").evaluate((e) => e.classList.contains("err")), false);

        // the second proxy fails: its chip says why, red
        await chips.nth(1).locator(".ips-proxy-test").click();
        await chips.nth(1).locator(".ips-proxy-said").waitFor({ state: "visible" });
        assert.deepEqual(seen.checks, [{ proxy: PX1 }, { proxy: PX2 }]);
        assert.equal((await chips.nth(1).locator(".ips-proxy-said").textContent()).trim(), x("Unreachable: {error}", { error: "dial tcp: i/o timeout" }));
        assert.equal(await chips.nth(1).locator(".ips-proxy-said").evaluate((e) => e.classList.contains("err")), true);
        // the first chip's answer is kept
        assert.equal((await chips.first().locator(".ips-proxy-said").textContent()).trim(), ["198.51.100.42", region, x("Reachable, {ms} ms", { ms: 80 })].filter(Boolean).join(" · "));
        assert.ok(await wider(page) <= 0.5, `the form reaches ${await wider(page)}px past the window`);
        assert.deepEqual(errors, []);
      });
    }
  }
}
