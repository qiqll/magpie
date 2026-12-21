// Run with Node's test runner and Playwright on the module path; see README.md.
// A new Claude account signed in in a container (claudectr) names its time
// zone and language on the page before it starts: /api/claude/mode's
// signInCtr shows the two fields with the file's defaults, and only what
// changed goes with the sign-in (ctrEnv), which stays with the account, so
// its container has the same. Nothing is drawn where sign-ins run on this
// machine. Chromium and WebKit, English and Chinese, the API is faked here.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const playwright = require("playwright");

const engines = (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"]);
const assets = path.resolve(__dirname, "../assets");
const MODE = { tui: true, ctr: true, signInCtr: true, ctrTZ: "Asia/Singapore", ctrLang: "en_US.UTF-8" };

for (const engine of engines) for (const lang of ["en", "zh"]) {
  test(`claude sign-in container env fields (${engine}, ${lang})`, async (t) => {
    const browser = await (engine === "webkit" ? playwright.webkit.launch() : playwright.chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const page = await browser.newPage({ viewport: { width: 420, height: 720 } });
    page.setDefaultTimeout(5000);
    page.setDefaultNavigationTimeout(60000);
    const errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    const posted = [];
    await page.route("**/*", async (route) => {
      const url = new URL(route.request().url());
      const json = (data, status) => route.fulfill({ json: data, status: status || 200 });
      if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"${lang}",theme:"light",web:true};` });
      if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
      if (url.pathname === "/api/state") return json({ agents: [], profiles: [], settings: { lang, theme: "light" } });
      if (url.pathname === "/api/providers") return json({ providers: [], presets: [], excluded: [], gateway: { running: true } });
      if (url.pathname === "/api/groups") return json({ groups: [] });
      if (url.pathname === "/api/claude/mode") return json(MODE);
      if (url.pathname === "/api/signin") {
        posted.push(route.request().postDataJSON());
        return json({ id: "c1", agent: "claude", state: "waiting", url: "https://claude.ai/oauth/authorize?x=1" });
      }
      if (/^\/api\/signin\/c\d+\/cancel$/.test(url.pathname)) return json({});
      if (/^\/api\/signin\/c\d+$/.test(url.pathname)) return new Promise(() => {});
      if (url.pathname.startsWith("/api/")) return json({});
      const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
      const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
      return route.fulfill({ body: await fs.readFile(file), contentType });
    });
    await page.context().route((url) => url.hostname !== "magpie.test", (route) => route.fulfill({ contentType: "text/html", body: "" }));
    await page.goto("http://magpie.test/");
    await page.waitForFunction((l) => state.settings.lang === l, lang);
    const openReady = () => page.evaluate(async () => {
      providers = providers || { providers: [], presets: [], plugins: [] };
      window.renderProviders = () => {
        const host = document.getElementById("csign") || Object.assign(document.createElement("div"), { id: "csign" });
        host.style.cssText = "position:fixed;inset:0 auto auto 0;width:100%;z-index:1000;";
        host.replaceChildren(signing ? renderSigning(subOf("claude") || { agent: "claude", name: "Claude Code" }) : "");
        document.body.append(host);
      };
      await signAsk({ agent: "claude", state: "ready", proxy: "" });
    });
    await openReady();
    const box = page.locator("#csign");
    const tz = box.locator('input[aria-label]').nth(0);
    const langIn = box.locator('input[aria-label]').nth(1);
    await page.waitForFunction(() => document.querySelectorAll("#csign .ctr-signin input").length === 2);
    assert.equal(await tz.inputValue(), "Asia/Singapore");
    assert.equal(await langIn.inputValue(), "en_US.UTF-8");
    assert.equal(await box.locator(".ctr-signin input").count(), 2);
    const w = await box.evaluate((root) => Math.max(...[...root.querySelectorAll("*")].map((e) => e.getBoundingClientRect().right)));
    assert.ok(w <= 420, `sheet reaches ${w}px`);
    // only the field changed goes with the sign-in
    await tz.fill("Asia/Tokyo");
    const req = page.waitForRequest((r) => new URL(r.url()).pathname === "/api/signin" && r.method() === "POST");
    await box.locator(".sign-start").click();
    await page.waitForFunction(() => signing?.state === "risk");
    await box.getByRole("button", { name: await page.evaluate(() => t("Sign in anyway")) }).click();
    assert.deepEqual((await req).postDataJSON().ctrEnv, { TZ: "Asia/Tokyo" });
    assert.equal(posted.length, 1);
    assert.deepEqual(errors, []);
  });
}

test(`claude sign-in without a container draws no env fields (chromium)`, async (t) => {
  const browser = await playwright.chromium.launch({ channel: "chromium" });
  t.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 420, height: 720 } });
  page.setDefaultTimeout(5000);
  page.setDefaultNavigationTimeout(60000);
  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    const json = (data) => route.fulfill({ json: data });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"en",theme:"light",web:true};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json({ agents: [], profiles: [], settings: { lang: "en", theme: "light" } });
    if (url.pathname === "/api/providers") return json({ providers: [], presets: [], excluded: [], gateway: { running: true } });
    if (url.pathname === "/api/groups") return json({ groups: [] });
    if (url.pathname === "/api/claude/mode") return json({ tui: true, ctr: true });
    if (url.pathname.startsWith("/api/")) return json({});
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    return route.fulfill({ body: await fs.readFile(file), contentType });
  });
  await page.context().route((url) => url.hostname !== "magpie.test", (route) => route.fulfill({ contentType: "text/html", body: "" }));
  await page.goto("http://magpie.test/");
  await page.waitForFunction(() => state.settings?.lang === "en");
  await page.evaluate(async () => {
    providers = providers || { providers: [], presets: [], plugins: [] };
    window.renderProviders = () => {
      const host = document.getElementById("csign") || Object.assign(document.createElement("div"), { id: "csign" });
      host.replaceChildren(signing ? renderSigning(subOf("claude") || { agent: "claude", name: "Claude Code" }) : "");
      document.body.append(host);
    };
    await signAsk({ agent: "claude", state: "ready", proxy: "" });
  });
  await page.waitForFunction(() => document.querySelector("#csign .sign-start"));
  await page.waitForTimeout(200);
  assert.equal(await page.locator("#csign .ctr-signin input").count(), 0);
});
