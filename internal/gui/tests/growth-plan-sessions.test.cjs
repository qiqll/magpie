// Run with Node's test runner and Playwright on the module path; see README.md.
// Settings › Growth policy's conversations at once by plan type (T-366):
// the plan types the providers list each has an input under the policy's
// own number, empty follows it; the policy is saved whole with them and
// read back, and one out of 1 to 100 is said in the page's language with
// the plan named, nothing saved. Every language, at a narrow and a wide
// window, in each engine asked for; no backend, the API is faked here.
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

function server(lang, saves, planSaves) {
  let cur = {
    theme: "light", lang, tray: "panel", currency: "usd", textSize: 100, proxy: "", version: "test", dir: "/test",
    lanURLs: [], redactWords: [], visionModels: [], imageGenModels: [],
    fx: { rate: 7.2, at: new Date().toISOString(), stale: false }, proxies: [],
    shareProviders: [{ id: "codex", name: "Codex" }], sharePlans: { codex: ["free", "pro"] }, shareTiers: [{ name: "free" }], shareMost: 1000,
    growthPolicyList: [...BUILTINS, { id: "mine", name: "Mine", kind: "ramp", start: 50, days: 14 }],
    growthInEffect: "mine",
  };
  return async (route) => {
    const req = route.request(), url = new URL(req.url());
    const json = (data) => route.fulfill({ json: data });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"${lang}",theme:"light",web:true};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json({ agents: [], profiles: [], settings: { lang, theme: "light" }, fx: cur.fx });
    if (url.pathname === "/api/providers") return json({ providers: [], presets: [], excluded: [], gateway: { running: true, window: true } });
    if (url.pathname === "/api/growth/preview") return json({ points: [{ day: 0, fiveHours: 50, week: 50 }], accounts: [] });
    if (url.pathname === "/api/settings/growth-policies") {
      const body = req.postDataJSON();
      saves.push(body);
      cur = { ...cur, growthPolicyList: [...BUILTINS, ...body.policies], growthInEffect: body.default };
      return json(cur);
    }
    if (url.pathname === "/api/settings/provider-plans") {
      const body = req.postDataJSON();
      planSaves.push(body);
      const providerPlans = { ...(cur.providerPlans || {}) };
      if (body.plans && body.plans.length) providerPlans[body.provider] = body.plans;
      else delete providerPlans[body.provider];
      const sharePlans = { ...cur.sharePlans };
      sharePlans[body.provider] = body.plans && body.plans.length ? body.plans : ["free", "pro"];
      cur = { ...cur, providerPlans, sharePlans };
      return json(cur);
    }
    if (url.pathname === "/api/settings") return json(cur);
    if (url.pathname === "/api/plugins") return json({ plugins: [] });
    if (url.pathname === "/api/usage/quotas" || url.pathname === "/api/usage" || url.pathname === "/api/accounts/keys") return json({});
    if (url.pathname === "/api/groups") return json({ groups: [], models: [] });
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
      test(`${engine} ${lang} ${width}: conversations at once by plan type are set, saved and refused`, async (t) => {
        const saves = [], planSaves = [];
        const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
        t.after(() => browser.close());
        const page = await (await browser.newContext({ viewport: { width, height: 900 }, reducedMotion: "reduce" })).newPage();
        page.setDefaultTimeout(5000);
        page.setDefaultNavigationTimeout(60000);
        const errors = [];
        page.on("pageerror", (e) => errors.push(e.message));
        await page.route("**/*", server(lang, saves, planSaves));
        await watchSettingsReads(page);

        await page.goto("http://magpie.test/?view=settings&tab=growth");
        await settingsDrawn(page);
        const box = page.locator("#growthList .gp-plan-caps");
        await box.waitFor();
        assert.equal((await box.locator(".gp-lab").first().textContent()).trim(), x("By plan type"));
        const pro = page.locator('#growthList .growth-sessions-plan[data-plan="codex/pro"]');
        const free = page.locator('#growthList .growth-sessions-plan[data-plan="codex/free"]');
        await pro.waitFor();
        await free.waitFor();
        // the row doesn't reach past the window
        const past = await page.evaluate(() => Math.max(...[...document.querySelectorAll("#growthList .gp-plan-caps, #growthList .gp-plan-caps *")].map((e) => e.getBoundingClientRect().right)) - document.documentElement.clientWidth);
        assert.ok(past <= 0.5, `the row reaches ${past}px past the window`);
        // a limit a plan type typed is saved with the policy, whole
        await pro.fill("2");
        await free.fill("1");
        await page.locator("#growthList .growth-save").click();
        await until(() => saves.length === 1);
        assert.deepEqual(saves[0].policies[0].sessionsByPlan, { "codex/pro": 2, "codex/free": 1 });
        assert.equal(saves[0].policies[0].sessions, undefined);
        // read back from the save's answer: the draft is gone (Save is shut
        // again) and the policy the page shows is the one saved
        await page.waitForFunction(() => document.querySelector("#growthList .growth-save")?.disabled === true);
        assert.equal(await pro.inputValue(), "2");
        assert.equal(await free.inputValue(), "1");
        // one out of range is said with its plan, in the page's language, and
        // nothing is sent
        await pro.fill("0");
        await page.locator("#growthList .growth-save").click();
        await page.locator("#growthList .growth-head .sub.err").waitFor();
        assert.equal((await page.locator("#growthList .growth-head .sub.err").textContent()).trim(), `Mine: ${x("{plan}: conversations at once are 1 to 100, or empty to follow the policy's", { plan: "codex/pro" })}`);
        assert.equal(saves.length, 1);
        // the provider's plan types are edited here too (T-365): a list
        // saved and read back after a reload, and its plans offered by
        // plan type
        const plansIn = page.locator('.growth-plans-input').first();
        await plansIn.waitFor();
        await plansIn.fill("free, pro, team");
        await plansIn.evaluate((el) => el.dispatchEvent(new Event("change", { bubbles: true })));
        await until(() => planSaves.length === 1);
        assert.deepEqual(planSaves[0], { provider: "codex", plans: ["free", "pro", "team"] });
        await page.reload();
        await settingsDrawn(page);
        const again = page.locator('.growth-plans-input').first();
        await again.waitFor();
        assert.equal(await again.inputValue(), "free, pro, team");
        await page.locator('#growthList .gp-plan-caps').waitFor();
        assert.equal(await page.locator('#growthList .growth-sessions-plan[data-plan="codex/team"]').count(), 1);
        assert.deepEqual(errors, []);
      });
    }
  }
}
