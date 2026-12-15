const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");

// A Claude subscription conversation goes back to the account that answered
// it after magpie restarted, where no run is left to ask and affinity keeps
// it only by a cache worth keeping (T-360). The Routing page says why the
// turn went there ("account"), as it does for every other reason affinity
// has.
const words = {
  en: ["Kept on", "past a restart"],
  zh: ["留在", "重启后"],
  "zh-TW": ["留在", "重新啟動後"],
  ja: ["に固定", "再起動後"],
  de: ["Bei", "Neustart"],
};

function routes(now) {
  const time = new Date(now.getTime() - 5000).toISOString();
  const at = new Date(now.getTime() - 65000).toISOString();
  const a = { id: "claude#a", provider: "claude", name: "Claude", kind: "account", who: "a@example.com", agent: "claude", model: "claude-opus-5-5" };
  return [{ id: 1, seq: 1, time, agent: "claude", model: "claude/claude-opus-5-5", provider: "claude", order: [a], done: true, status: 200, ms: 20,
    affinity: { mode: "", turn: 2, last: "", lastTurn: 1, at, kept: true, why: "account" },
    tries: [{ id: a.id, model: "claude-opus-5-5", start: time, done: true, status: 200, ms: 20 }] }];
}

function serve(lang, getRoutes, now) {
  const assets = path.resolve(__dirname, "../assets");
  return async (route) => {
    const url = new URL(route.request().url());
    const json = (data) => route.fulfill({ json: data });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs={lang:"${lang}",theme:"light",web:true};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window={};" });
    if (url.pathname === "/api/state") return json({ agents: [], profiles: [], settings: { lang, theme: "light" } });
    if (url.pathname === "/api/gateway/trace") {
      if (url.searchParams.has("wait")) return;
      return json({ mine: true, now: now.toISOString(), seq: 1, totals: { requests: 1, rerouted: 0, errors: 0 }, routes: getRoutes() });
    }
    if (url.pathname === "/api/gateway/history") return json({ cut: false, days: [], routes: [] });
    if (url.pathname === "/api/groups") return json({ groups: [] });
    if (url.pathname === "/api/providers") return json({ providers: [], presets: [], excluded: [], gateway: { running: true, window: true } });
    if (url.pathname.startsWith("/api/")) return json({});
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml" }[path.extname(file)];
    await route.fulfill({ body: await fs.readFile(file).catch(() => ""), contentType });
  };
}

for (const engine of process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"]) {
  for (const width of [1100, 420]) {
    for (const lang of Object.keys(words)) {
      test(`${engine} ${width} ${lang}: affinity says a conversation went back to its account`, async (t) => {
        const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
        t.after(() => browser.close());
        const page = await browser.newPage({ viewport: { width, height: 900 } });
        page.setDefaultTimeout(5000);
        page.setDefaultNavigationTimeout(60000);
        const errors = [];
        page.on("pageerror", (e) => errors.push(e.message));
        const now = new Date();
        const rs = routes(now);
        await page.route("**/*", serve(lang, () => rs, now));
        await page.goto("http://magpie.test/?view=routing");
        await page.waitForFunction(() => /\d/.test(document.body.innerText) && document.querySelector(".rt-cap")?.textContent);
        const text = await page.evaluate(() => document.body.innerText + "\n" + document.querySelector(".rt-cap").textContent);
        for (const w of words[lang]) assert.ok(text.includes(w), `${lang}: ${w} not in\n${text}`);
        assert.doesNotMatch(text, /\{(who|first|n)\}/);
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true, "no sideways scroll");
        assert.deepEqual(errors, []);
      });
    }
  }
}
