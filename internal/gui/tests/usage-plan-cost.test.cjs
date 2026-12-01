// The desktop Usage surface, with quota and usage responses from fixtures.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");

const assets = path.resolve(process.env.MAGPIE_ASSETS || path.join(__dirname, "../assets"));

for (const engine of process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"]) {
  test(`${engine}: Usage changes price basis and opens the exact quota window`, async (t) => {
    const browser = await (engine === "chromium" ? chromium.launch({ channel: "chromium" }) : webkit.launch());
    t.after(() => browser.close());
    const page = await browser.newPage({ viewport: { width: 1120, height: 850 }, reducedMotion: "reduce" });
    page.setDefaultTimeout(6000);
    const errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    const end = new Date();
    end.setMilliseconds(347);
    const to = end.toISOString(), from = new Date(+end - 86400e3).toISOString();
    const period = from + ".." + to;
    const overview = [], ledger = [];
    let planConfig = null;
    const settings = { theme: "light", lang: "en", currency: "usd" };
    const totals = { calls: 1, errors: 0, input: 100, output: 3, unpriced: 0, series: [], bucket: "day", models: [], agents: [], accounts: [] };
    const card = { provider: "codex", name: "Codex", plan: "Pro", user: "demo@example.test", windows: [{
      name: "Weekly", used: 30, startsAt: from, resetsAt: new Date(+end + 6 * 86400e3).toISOString(),
      trayKind: "7d", period: 7 * 86400, holds: { tokens: 1000, priced: true, cost: 100, used: 30, routed: { calls: 1 } },
      usageCost: { from, to, window: "Weekly",
        api: { cost: 3, priced: 1, unpriced: 0 }, plan: { cost: 0.6, priced: 1, unpriced: 0 } },
    }] };
    await page.route("**/*", async (route) => {
      const { pathname, searchParams: q } = new URL(route.request().url());
      const json = (data) => route.fulfill({ json: data });
      if (pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: 'window.bootPrefs = {lang:"en",theme:"light",web:true};' });
      if (pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
      if (pathname === "/api/state") return json({ agents: [], profiles: [], settings });
      if (pathname === "/api/settings") return json(settings);
      if (pathname === "/api/providers") return json({ providers: [], presets: [], excluded: [], gateway: { running: true, window: true } });
      if (pathname === "/api/usage") {
        overview.push(Object.fromEntries(q));
        return json({ ...totals, period: q.get("period"), cost: q.get("costBasis") === "plan" ? 0.6 : 3 });
      }
      if (pathname === "/api/usage/quotas") return json([card]);
      if (pathname === "/api/usage/plan") {
        if (route.request().method() === "POST") planConfig = route.request().postDataJSON();
        return json({ plan: planConfig?.plan || null });
      }
      if (pathname === "/api/usage/quotas/history" || pathname === "/api/plugins") return json([]);
      if (pathname === "/api/usage/requests") {
        ledger.push(Object.fromEntries(q));
        return json({ ...totals, period: q.get("period"), cost: q.get("costBasis") === "plan" ? 0.6 : 3,
          rows: [], total: 0, by: {}, providers: [], purposes: [], callerKeys: [] });
      }
      if (pathname === "/api/usage/heatmap") return json({ days: [] });
      if (pathname === "/api/groups") return json({ groups: [], models: [] });
      if (pathname === "/api/sessions") return json({ sessions: [], dirs: [] });
      if (pathname.startsWith("/api/")) return json({});
      const file = path.join(assets, pathname === "/" ? "index.html" : pathname);
      const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
      try { return await route.fulfill({ body: await fs.readFile(file), contentType }); }
      catch { return route.fulfill({ status: 404, body: "" }); }
    });
    await page.goto("http://magpie.test/?view=usage");
    const basis = page.locator("#usageCostBasis");
    const windowCost = page.locator(".quota-window-cost");
    await windowCost.waitFor();
    assert.match(await windowCost.textContent(), /\$3/);
    const more = page.locator(".us-more").first();
    await more.focus();
    await more.press("Enter");
    await page.getByText("Set plan price and allowance", { exact: true }).click();
    const editor = page.locator("form.price-ask");
    await editor.locator('input[name="price"]').fill("10");
    await editor.getByRole("button", { name: /Use .* estimate/ }).click();
    assert.equal(await editor.locator('input[name="quota"]').inputValue(), "100");
    const saved = page.waitForResponse((r) => r.url().endsWith("/api/usage/plan") && r.request().method() === "POST");
    await editor.getByRole("button", { name: "Save", exact: true }).click();
    await saved;
    await editor.waitFor({ state: "detached" });
    assert.equal(planConfig.account, "demo@example.test");
    assert.equal(planConfig.plan.price, 10);
    assert.equal(planConfig.plan.quota, 100);
    assert.equal(planConfig.plan.quotaPer, "week");
    await basis.focus();
    await basis.press("Enter");
    const plan = page.getByRole("menuitemradio", { name: /Plan-equivalent cost/ });
    await plan.waitFor();
    const priced = page.waitForResponse((r) => r.url().includes("/api/usage?") && r.url().includes("costBasis=plan"));
    await plan.click();
    await priced;
    await page.waitForFunction(() => /\$0\.6/.test(document.querySelector(".quota-window-cost")?.textContent || ""));
    assert.equal(overview.at(-1).period, overview[0].period);
    const opened = page.waitForResponse((r) => r.url().includes("/api/usage/requests?") && r.url().includes("quotaWindow=Weekly"));
    await windowCost.click();
    await opened;
    assert.equal(ledger.at(-1).period, period);
    assert.equal(ledger.at(-1).provider, "codex");
    assert.equal(ledger.at(-1).account, "demo@example.test");
    assert.equal(ledger.at(-1).costBasis, "plan");
    const caption = page.locator("#period .range-opt");
    await caption.click();
    const menu = page.locator(".range-menu");
    await menu.waitFor();
    const fields = menu.locator(".rm-times:not(.rm-hours) .rm-time");
    assert.equal(await fields.count(), 2);
    await fields.first().fill("08:30");
    const adjusted = page.waitForResponse((r) => r.url().includes("/api/usage/requests?") && new URL(r.url()).searchParams.get("period")?.includes("T08:30"));
    await fields.first().press("Enter");
    await adjusted;
    assert.equal(ledger.at(-1).account, "demo@example.test");
    assert.equal(ledger.at(-1).quotaWindow, "Weekly");
    assert.equal(ledger.at(-1).costBasis, "plan");
    assert.deepEqual(errors, []);
  });
}
