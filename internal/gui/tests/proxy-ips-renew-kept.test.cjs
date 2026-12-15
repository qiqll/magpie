// Run with Node's test runner and Playwright on the module path; see README.md.
// T-363: a recorded renewal belongs to the IP, not to that page's form, so
// saving the list from Models › Proxy IPs for another reason must carry it
// back: editing an IP's name there leaves its renew as it was, and nothing
// else about its record changes. No backend; the API is faked here.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");

const assets = path.resolve(__dirname, "../assets");
const AT = "2026-12-01T02:30:00Z";

function serve(seen) {
  const ipsOf = () => [{ ip: "203.0.113.7", name: seen.name, proxies: ["http://1.2.3.4:8080"], renew: { state: seen.state, at: AT } }];
  const settings = { lang: "en", theme: "light", tray: "panel", proxies: [] };
  return async (route) => {
    const req = route.request(), url = new URL(req.url());
    const json = (data) => route.fulfill({ json: data });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"en",theme:"light",web:true};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json({ agents: [], profiles: [], settings });
    if (url.pathname === "/api/settings") return json(settings);
    if (url.pathname === "/api/providers") return json({ providers: [], presets: [], excluded: [], gateway: { running: true, window: true } });
    if (url.pathname === "/api/ips" && req.method() === "GET") return json({ ips: ipsOf(), rev: seen.rev });
    if (url.pathname === "/api/ips" && req.method() === "POST") {
      const body = req.postDataJSON();
      seen.posts.push(body);
      seen.name = body.ips[0].name;
      return json({ ips: ipsOf(), rev: seen.rev });
    }
    if (url.pathname.startsWith("/api/")) return json({});
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    try { await route.fulfill({ body: await fs.readFile(file), contentType }); } catch { await route.fulfill({ status: 404, body: "" }); }
  };
}

for (const engine of (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"])) {
  test(`${engine}: an IP's recorded renewal survives another edit saved from its page`, async (t) => {
    const seen = { posts: [], name: "Tokyo", state: "renewed", rev: "r1" };
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const page = await (await browser.newContext({ viewport: { width: 900, height: 800 }, reducedMotion: "reduce" })).newPage();
    page.setDefaultTimeout(5000);
    page.setDefaultNavigationTimeout(60000);
    const errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    await page.route("**/*", serve(seen));
    await page.goto("http://magpie.test/?view=ips");
    const row = page.locator('.ips-row[data-ip="203.0.113.7"]');
    await row.waitFor();
    await row.locator(".ips-edit").click();
    const form = page.locator(".ips-form");
    await form.locator(".ips-in-name").fill("Tokyo 2");
    await form.locator(".ips-save").click();
    await page.waitForFunction(() => !document.querySelector(".ips-form"));
    assert.equal(seen.posts.length, 1);
    assert.equal(seen.posts[0].ips[0].name, "Tokyo 2");
    assert.deepEqual(seen.posts[0].ips[0].renew, { state: "renewed", at: AT }, "the renewal went with the save");
    assert.deepEqual(errors, []);
  });
}
