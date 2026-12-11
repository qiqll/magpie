// Run with Node's test runner and Playwright on the module path; see README.md.
// The Sessions page marks each session with the subscription account that
// answered it, as the gateway recorded it (sessions/manage's accounts):
// the account's first four letters as a chip on the row, the whole account
// in its title, "+N" when a failover answered on more than one. Above the
// list, each account's sessions are counted. A session no account answered
// (a key, or no call through magpie) has no chip. In English and Chinese,
// Chromium and WebKit.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");

const assets = path.resolve(__dirname, "../assets");
const at = (min) => new Date(Date.now() - min * 60e3).toISOString();
const sess = (id, accounts) => ({
  agent: "claude", id, cwd: "/work/app", title: id, start: at(20), last: at(1), models: [],
  messages: 1, files: 1, deletable: true, ...(accounts ? { accounts } : {}),
});

const ALICE = "alice@example.com", BOB = "bob@example.com";

function serve(lang) {
  const sessions = [
    sess("a-1", [ALICE]), sess("a-2", [ALICE]), sess("a-3", [ALICE]),
    sess("b-1", [BOB]),
    // a conversation a failover answered on two accounts shows the first
    sess("both", [BOB, ALICE]),
    sess("keyed"),
  ];
  const state = { agents: [], profiles: [], settings: { lang, theme: "light" } };
  return async (route) => {
    const url = new URL(route.request().url());
    const json = (data) => route.fulfill({ json: data });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"${lang}",theme:"light",web:true};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json(state);
    if (url.pathname === "/api/plugins") return json({ plugins: [] });
    if (url.pathname === "/api/groups") return json({ groups: [] });
    if (url.pathname === "/api/providers") return json({ providers: [], presets: [], excluded: [], gateway: { running: true, window: true } });
    if (url.pathname === "/api/sessions/manage") {
      return json({
        agents: [{ agent: "claude", count: sessions.length, deletable: true, name: "Claude Code", icon: "claudecode-color" }],
        agent: "claude", sessions, terminal: true, trash: [], trashDir: "~/trash",
      });
    }
    if (url.pathname.startsWith("/api/")) return json({});
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    await route.fulfill({ body: await fs.readFile(file), contentType });
  };
}

const words = {
  en: { nav: "Sessions", accounts: "Accounts" },
  zh: { nav: "会话", accounts: "账号" },
};

for (const engine of (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"])) {
  for (const lang of ["en", "zh"]) {
    const w = words[lang];
    test(`${engine} ${lang}: each session is marked with the account that answered it`, async (t) => {
      const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
      const page = await (await browser.newContext({ viewport: { width: 900, height: 560 }, reducedMotion: "reduce" })).newPage();
      t.after(() => browser.close());
      page.setDefaultTimeout(5000);
      page.setDefaultNavigationTimeout(60000);
      const errors = [];
      page.on("pageerror", (e) => errors.push(e.message));
      await page.route("**/*", serve(lang));
      await page.goto("http://magpie.test/?view=providers");
      await page.locator("#nav").getByRole("button", { name: w.nav, exact: true }).click();
      const view = page.locator("#view-sessions");
      const row = (id) => view.locator(`.row.sm-sess[data-id="${id}"]`);
      await row("a-1").waitFor();

      // the row marks the account its calls were answered by, the whole
      // account in the title
      const badge = row("a-1").locator(".sm-acct");
      assert.equal((await badge.textContent()).trim(), "alic");
      assert.equal(await badge.getAttribute("title"), ALICE);
      assert.equal((await row("b-1").locator(".sm-acct").textContent()).trim(), "bob");
      // a failover's second account is "+1", both whole in the title
      const both = row("both").locator(".sm-acct");
      assert.equal((await both.textContent()).replace(/\s+/g, ""), "bob+1");
      assert.equal(await both.getAttribute("title"), BOB + ", " + ALICE);
      // no account answered it: no chip
      assert.equal(await row("keyed").locator(".sm-acct").count(), 0);

      // the accounts' sessions, counted over the list, the most first
      const bar = view.locator(".sm-accts");
      assert.equal((await bar.locator(".sm-accts-label").textContent()).trim(), w.accounts);
      assert.deepEqual(await bar.locator(".sm-acct").allInnerTexts(), ["alic 4", "bob 2"]);
      // Hide accounts blurs the chips too: four letters are no pattern the
      // masking finds in the text
      await page.evaluate(() => window.hideAccounts.set(true));
      await page.waitForFunction(() => document.body.classList.contains("masked"));
      const blurred = await view.locator(".sm-acct").evaluateAll((es) => es.map((e) => getComputedStyle(e).filter));
      assert(blurred.length && blurred.every((f) => f.startsWith("blur")), `chips not blurred: ${blurred}`);
      await page.evaluate(() => window.hideAccounts.set(false));
      // the filter finds a session by its account too
      await view.locator(".sm-filter").fill("bob");
      await row("a-1").waitFor({ state: "detached" });
      assert.equal(await row("b-1").count(), 1);
      assert.deepEqual(errors, []);
    });
  }
}
