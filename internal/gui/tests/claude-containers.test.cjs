// Run with Node's test runner and Playwright on the module path; see README.md.
// The Claude Code editor shows the accounts' containers (claudectr, T-308):
// with claude-containers.json turning them on (/api/claude/mode's ctr),
// an "Accounts in containers" row under "Claude Code runs as" lists each
// account in the file with its container's state (Running, Not made yet,
// Stopped, or On this machine for one the file doesn't turn on), the
// container's name on hover, and why its runs fail when they do. Nothing
// there sets anything (the owner, 12-07: the file and `magpie claude-ctr`
// do). Here:
// - on: the row, its states in the reader's language, an error said, the
//   row inside the window at 420 wide, and the state read once;
// - why no container runs from this magpie at all, said on the row;
// - the file not turning them on: no row, and the state never read;
// - the state that can't be read: no row, and no error on the page.
// Chromium and WebKit, 900 and 420 wide, in every language, the API faked.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");

const assets = path.resolve(__dirname, "../assets");
const USER = "me@example.invalid";
const claude = { id: "claude", name: "Claude Code", icon: "claude", models: [{ id: "claude-opus-5-5", on: true }], agents: [], key: {},
  account: { agent: "claude", agentName: "Claude Code", agentIcon: "claude", user: USER, logins: [{ user: USER, plan: "max", active: true, on: true }] } };

const STATES = {
  on: { on: true, accounts: [
    { email: "alice@example.invalid", container: "magpie-claude-0123456789abcdef", state: "running" },
    { email: "bob@example.invalid", container: "magpie-claude-1123456789abcdef" },
    { email: "carol-with-a-rather-long-address@example.invalid", container: "magpie-claude-2123456789abcdef", state: "exited",
      error: "no Linux magpie 1.2.3 for the containers in /home/me/.cache/magpie/claude-ctr-tools: run `magpie claude-ctr tools update`" },
    { email: "dave@example.invalid" },
  ] },
  problem: { on: true, problem: "Claude accounts run in containers on a Linux host only", accounts: [{ email: "alice@example.invalid", container: "magpie-claude-0123456789abcdef" }] },
};

// each language's words, as the i18n table has them
const W = {
  en: { row: "Accounts in containers", running: "Running", none: "Not made yet", stopped: "Stopped", here: "On this machine" },
  zh: { row: "在容器中运行的账号", running: "运行中", none: "尚未创建", stopped: "已停止", here: "本机" },
  "zh-TW": { row: "在容器中執行的帳號", running: "執行中", none: "尚未建立", stopped: "已停止", here: "本機" },
  ja: { row: "コンテナで動くアカウント", running: "実行中", none: "未作成", stopped: "停止中", here: "このマシン上" },
  de: { row: "Konten in Containern", running: "Läuft", none: "Noch nicht angelegt", stopped: "Gestoppt", here: "Auf diesem Rechner" },
};

function serve(lang, ctr, state, reads) {
  const settings = { lang, theme: "light", redact: true };
  return async (route) => {
    const url = new URL(route.request().url());
    const json = (data) => route.fulfill({ json: data });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"${lang}",theme:"light",web:false};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json({ agents: [], profiles: [], settings });
    if (url.pathname === "/api/settings") return json(settings);
    if (url.pathname === "/api/providers") return json({ providers: [claude], presets: [], excluded: [], gateway: { running: true, window: true }, plugins: [] });
    if (url.pathname === "/api/claude/mode") return json({ tui: true, ...(ctr ? { ctr: true } : {}) });
    if (url.pathname === "/api/claude/containers") {
      reads.n++;
      if (!state) return route.fulfill({ status: 500, contentType: "application/json", body: JSON.stringify({ error: "claude-containers.json: unexpected end of JSON input" }) });
      return json(state);
    }
    if (url.pathname === "/api/groups") return json({ groups: [], pools: [] });
    if (url.pathname.startsWith("/api/")) return json({});
    if (!/^\/[\w./-]*$/.test(url.pathname) || url.host !== "magpie.test") return route.fulfill({ status: 404, body: "" });
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    try { await route.fulfill({ body: await fs.readFile(file), contentType }); } catch { await route.fulfill({ status: 404, body: "" }); }
  };
}

async function openEditor(browser, lang, ctr, state, width = 900) {
  const page = await (await browser.newContext({ viewport: { width, height: 760 } })).newPage();
  page.setDefaultTimeout(5000);
  page.setDefaultNavigationTimeout(60000);
  const errors = [], reads = { n: 0 };
  page.on("pageerror", (e) => errors.push(e.message));
  await page.route("**/*", serve(lang, ctr, state, reads));
  await page.goto("http://magpie.test/?view=providers");
  // the first draw waits on the page's first reads: a load's room, not a click's (#4470)
  const row = page.locator('.row.provider[data-id="claude"]');
  await row.waitFor({ timeout: 60000 });
  await row.click();
  await page.mouse.move(0, 0);
  await page.locator("#modal .ebody").waitFor();
  await page.locator("#modal .cc-run").waitFor();
  return { page, errors, reads };
}

// the row's label, and its list
const label = (page) => page.locator("#modal .claude-mode > label").nth(1);
const list = (page) => page.locator("#modal .claude-mode .cc-ctrs");

for (const engine of (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"])) {
  for (const width of [900, 420]) for (const lang of Object.keys(W)) {
    const w = W[lang];
    test(`${engine} ${width} ${lang}: each account's container and its state, in the reader's language`, async (t) => {
      const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
      t.after(() => browser.close());
      const { page, errors, reads } = await openEditor(browser, lang, true, STATES.on, width);
      await list(page).locator(".cc-ctr").first().waitFor();
      assert.equal((await label(page).textContent()).trim(), w.row);
      const rows = await list(page).locator(".cc-ctr").evaluateAll((rs) => rs.map((r) => ({
        who: r.querySelector(".who").textContent, st: r.querySelector(".st").textContent, on: r.querySelector(".st").classList.contains("on"),
        title: r.title, bad: r.querySelector(".cc-said.bad")?.textContent || "" })));
      assert.deepEqual(rows, [
        { who: "alice@example.invalid", st: w.running, on: true, title: "magpie-claude-0123456789abcdef", bad: "" },
        { who: "bob@example.invalid", st: w.none, on: false, title: "magpie-claude-1123456789abcdef", bad: "" },
        { who: "carol-with-a-rather-long-address@example.invalid", st: w.stopped, on: false, title: "magpie-claude-2123456789abcdef", bad: STATES.on.accounts[2].error },
        { who: "dave@example.invalid", st: w.here, on: false, title: "", bad: "" },
      ]);
      // nothing there to set: the file and `magpie claude-ctr` set it
      assert.equal(await list(page).locator("button, input, select, a").count(), 0);
      assert(await list(page).evaluate((e) => { const r = e.getBoundingClientRect(); return r.width > 0 && r.right <= innerWidth + 1 && e.scrollWidth <= e.clientWidth + 1; }), `the list fits at ${width}`);
      // under the mode's own row
      assert(await label(page).evaluate((l) => l.compareDocumentPosition(document.querySelector("#modal .cc-run")) & Node.DOCUMENT_POSITION_PRECEDING));
      assert.equal(reads.n, 1, "the state is read once");
      assert.deepEqual(errors, []);
    });
  }

  test(`${engine}: why no container runs from this magpie is said on the row`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const { page, errors } = await openEditor(browser, "en", true, STATES.problem);
    await list(page).locator(".cc-said.bad").first().waitFor();
    assert.equal((await list(page).locator(":scope > .cc-said.bad").textContent()).trim(), STATES.problem.problem);
    assert.equal(await list(page).locator(".cc-ctr").count(), 1);
    assert.deepEqual(errors, []);
  });

  test(`${engine}: with the containers off, no row, and their state isn't read`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const { page, errors, reads } = await openEditor(browser, "en", false, STATES.on);
    await page.waitForTimeout(300);
    assert.equal(await page.locator("#modal .cc-ctrs").count(), 0);
    assert.equal(await page.locator("#modal .claude-mode > label").count(), 1);
    assert.equal(reads.n, 0, "nothing is read for a row not shown");
    assert.deepEqual(errors, []);
  });

  test(`${engine}: a state that can't be read leaves no row and no error`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const { page, errors, reads } = await openEditor(browser, "en", true, null);
    for (let i = 0; i < 100 && reads.n < 1; i++) await page.waitForTimeout(50);
    await page.waitForFunction(() => !document.querySelector("#modal .cc-ctrs"));
    assert.equal(await page.locator("#modal .claude-mode > label").count(), 1);
    assert.deepEqual(errors, []);
  });
}
