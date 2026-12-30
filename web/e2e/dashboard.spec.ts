import { expect, test, type Page } from "@playwright/test";
import { createClient } from "../../sdk/ts/src/index";
import { ADMIN_TOKEN } from "../playwright.config";

async function signIn(page: Page) {
  await page.goto("/");
  await page.getByLabel("Admin token").fill(ADMIN_TOKEN);
  await page.getByRole("button", { name: "Sign in" }).click();
  // exact: the login page's "Feature Flags" heading must not count.
  await expect(page.getByRole("heading", { name: "Flags", exact: true })).toBeVisible();
}

test("seeded flags are listed and the debugger explains evaluations", async ({ page }) => {
  await signIn(page);
  await expect(page.getByText("New checkout flow")).toBeVisible();
  await page.getByRole("link", { name: "Debugger" }).click();
  await page.getByRole("button", { name: "Evaluate" }).click();
  const row = page.getByTestId("eval-row").filter({ hasText: "new-checkout" });
  await expect(row).toContainText("matched rule 1 (beta)");
});

test("a targeting change made in the dashboard reaches a live SDK and the audit log", async ({ page, request }) => {
  const flagKey = `e2e-${Date.now()}`;
  const auth = { Authorization: `Bearer ${ADMIN_TOKEN}` };
  const keyRes = await request.post("/api/v1/environments/development/keys", { headers: auth, data: { name: "e2e" } });
  const { secret } = (await keyRes.json()) as { secret: string };

  // A real TypeScript SDK client, streaming from the same server.
  const sdk = createClient({ baseUrl: test.info().project.use.baseURL!, sdkKey: secret, logger: { warn: () => {}, error: () => {} } });
  await sdk.waitForInitialization(5000);

  await signIn(page);
  await page.getByRole("button", { name: "New flag" }).click();
  const dialog = page.getByRole("dialog", { name: "New flag" });
  await dialog.getByLabel("Name").fill("E2E rollout");
  await dialog.getByLabel("Key (used in code)").fill(flagKey);
  await dialog.getByRole("button", { name: "Create flag" }).click();
  await expect(page.getByRole("heading", { name: "E2E rollout" })).toBeVisible();

  const pro = { key: "user-1", attributes: { plan: "pro" } };
  const free = { key: "user-2", attributes: { plan: "free" } };
  await expect.poll(() => sdk.variationDetail(flagKey, pro).reason.kind).toBe("OFF");

  // Turn on, add a rule for pro users, serve false by default.
  await page.getByRole("switch", { name: "Targeting enabled" }).click();
  await page.getByRole("button", { name: "+ Add rule" }).click();
  await page.getByLabel("Attribute 1").fill("plan");
  await page.getByLabel("Values 1").fill("pro");
  await page.getByLabel("Default rule: serve").selectOption({ label: "Off" });
  await page.getByLabel("Change comment").fill("pro users first");
  await page.getByRole("button", { name: "Save changes" }).click();
  await expect(page.getByText(/^Saved\./)).toBeVisible();

  await expect.poll(() => sdk.boolVariation(flagKey, pro, false), { timeout: 5000 }).toBe(true);
  expect(sdk.boolVariation(flagKey, free, true)).toBe(false);
  expect(sdk.variationDetail(flagKey, pro).reason).toMatchObject({ kind: "RULE_MATCH", ruleIndex: 0 });

  // The header toggle turns it off again, also live.
  await page.getByRole("switch", { name: "Toggle in development" }).click();
  await expect.poll(() => sdk.variationDetail(flagKey, pro).reason.kind, { timeout: 5000 }).toBe("OFF");

  await page.getByRole("tab", { name: "History" }).click();
  const rows = page.getByTestId("audit-row");
  await expect(rows.first()).toContainText("turned the flag off");
  await rows.filter({ hasText: "pro users first" }).click();
  await expect(page.getByTestId("diff")).toContainText('"attribute": "plan"');
  await sdk.close();
});

test("conflicting edits from two tabs are detected, not overwritten", async ({ browser }) => {
  // (An untouched editor simply reloads to the newer version; see TargetingEditor.)
  const ctx = await browser.newContext();
  const a = await ctx.newPage();
  await signIn(a);
  await a.goto("/flags/banner-text");
  const b = await ctx.newPage();
  await b.goto("/flags/banner-text");

  // b starts an edit; a saves first.
  await b.getByLabel("Off variation").selectOption({ label: "Beta" });
  await a.getByLabel("Default rule: serve").selectOption({ label: "Sale" });
  await a.getByRole("button", { name: "Save changes" }).click();
  await expect(a.getByText(/^Saved\./)).toBeVisible();

  // Live events warn b while still editing, and saving is refused, not merged blindly.
  await expect(b.getByText("Someone else saved this flag while you were editing")).toBeVisible({ timeout: 3000 });
  await b.getByRole("button", { name: "Save changes" }).click();
  await expect(b.getByRole("alert")).toContainText("Someone else changed this");
  await ctx.close();
});

test("SDK keys: the secret is shown once and revoking it works", async ({ page }) => {
  await signIn(page);
  await page.getByRole("link", { name: "SDK keys" }).click();
  await page.getByLabel("Key name").fill("e2e-revoke");
  await page.getByRole("button", { name: "Create key" }).click();
  await expect(page.getByTestId("new-secret")).toContainText("ffsdk_");
  await page.getByRole("button", { name: "Done" }).click();
  const row = page.getByRole("row").filter({ hasText: "e2e-revoke" });
  await row.getByRole("button", { name: "Revoke" }).click();
  await expect(row).toContainText("revoked");
});

test("a change in one browser shows up in another within moments (live events, no reload)", async ({ browser, request }) => {
  const flagKey = `live-${Date.now()}`;
  await request.post("/api/v1/flags", { headers: { Authorization: `Bearer ${ADMIN_TOKEN}` }, data: { key: flagKey, kind: "boolean" } });
  const [a, b] = [await browser.newPage(), await browser.newPage()];
  await signIn(a);
  await signIn(b);
  await expect(b.getByRole("status")).toHaveText("Live");
  const swA = a.getByRole("switch", { name: `Toggle ${flagKey} in development` });
  const swB = b.getByRole("switch", { name: `Toggle ${flagKey} in development` });
  await expect(swB).toHaveAttribute("aria-checked", "false");
  await swA.click();
  await expect(swA).toHaveAttribute("aria-checked", "true");
  // Polling would take 10s; the event stream makes it near-immediate.
  await expect(swB).toHaveAttribute("aria-checked", "true", { timeout: 3000 });
});

test("creating an environment adds it to the switcher", async ({ page }) => {
  await signIn(page);
  const name = `QA ${Date.now()}`;
  await page.getByRole("button", { name: "New environment" }).click();
  const dialog = page.getByRole("dialog", { name: "New environment" });
  await dialog.getByLabel("Name").fill(name);
  await dialog.getByRole("button", { name: "Create environment" }).click();
  await expect(page.getByLabel("Environment").locator("option:checked")).toHaveText(name);
});

test("rules can be duplicated and saved from the keyboard; the list sorts by column", async ({ page, request }) => {
  const flagKey = `e2e-dup-${Date.now()}`;
  const auth = { Authorization: `Bearer ${ADMIN_TOKEN}` };
  await request.post("/api/v1/flags", { headers: auth, data: { key: flagKey, name: "Aaa duplicate rule", kind: "boolean" } });

  await signIn(page);
  // Sorting by name puts the "Aaa…" flag first; reversing moves it off the top.
  const firstFlag = page.getByRole("row").nth(1).getByRole("link");
  await expect(firstFlag).toHaveText("Aaa duplicate rule");
  await page.getByRole("button", { name: /^Flag/ }).click();
  await expect(page.getByRole("columnheader", { name: /Flag/ })).toHaveAttribute("aria-sort", "descending");
  await expect(firstFlag).not.toHaveText("Aaa duplicate rule");

  await page.goto(`/flags/${flagKey}`);
  await page.getByRole("button", { name: "+ Add rule" }).click();
  await page.getByLabel("Rule 1 description").fill("pro");
  await page.getByLabel("Attribute 1").fill("plan");
  await page.getByLabel("Values 1").fill("pro");
  await page.getByRole("button", { name: "Duplicate rule 1" }).click();
  await expect(page.getByLabel("Rule 2 description")).toHaveValue("pro (copy)");
  await page.getByLabel("Change comment").press("ControlOrMeta+s");
  await expect(page.getByText(/^Saved\./)).toBeVisible();

  const res = await request.get(`/api/v1/flags/${flagKey}`, { headers: auth });
  const flag = (await res.json()) as { environments: Record<string, { rules: { description: string }[] }> };
  expect(flag.environments.development!.rules.map((r) => r.description)).toEqual(["pro", "pro (copy)"]);
});

test("evaluations made by an SDK show up as usage", async ({ page, request }) => {
  const flagKey = `e2e-usage-${Date.now()}`;
  const auth = { Authorization: `Bearer ${ADMIN_TOKEN}` };
  await request.post("/api/v1/flags", { headers: auth, data: { key: flagKey, name: "Usage flag" } });
  const keyRes = await request.post("/api/v1/environments/development/keys", { headers: auth, data: { name: "e2e usage" } });
  const { secret } = (await keyRes.json()) as { secret: string };
  const sdk = createClient({ baseUrl: test.info().project.use.baseURL!, sdkKey: secret, logger: { warn: () => {}, error: () => {} } });
  await sdk.waitForInitialization(5000);
  for (let i = 0; i < 25; i++) sdk.boolVariation(flagKey, { key: `u${i}` }, true);
  await sdk.close(); // sends the report
  await expect
    .poll(async () => ((await (await request.get(`/api/v1/flags/${flagKey}/usage`, { headers: auth })).json()) as { environments: Record<string, { total: number }> }).environments.development!.total, { timeout: 5000 })
    .toBe(25);

  await signIn(page);
  await expect(page.getByRole("row").filter({ hasText: flagKey })).toContainText("25just now");
  await page.goto(`/flags/${flagKey}`);
  await page.getByRole("tab", { name: "Usage" }).click();
  await expect(page.getByRole("heading", { name: "25 evaluations in development, last 7 days" })).toBeVisible();
  await expect(page.getByTestId("usage-row")).toHaveText(["Off25100.0%"]);
  await page.getByRole("tab", { name: "Settings" }).click();
  await expect(page.getByTestId("still-in-use")).toContainText("25 evaluations in development");
});

test("a change scheduled in the dashboard is listed, and a due one is applied and shown live", async ({ page, request }) => {
  const flagKey = `e2e-sched-${Date.now()}`;
  const auth = { Authorization: `Bearer ${ADMIN_TOKEN}` };
  await request.post("/api/v1/flags", { headers: auth, data: { key: flagKey, name: "Scheduled flag" } });
  await signIn(page);
  await page.goto(`/flags/${flagKey}`);
  await page.getByRole("tab", { name: "Schedule" }).click();
  await page.getByLabel("Scheduled state").selectOption("off");
  await page.getByLabel("Schedule comment").fill("end of sale");
  await page.getByRole("button", { name: "Schedule change" }).click();
  await expect(page.getByTestId("scheduled-row")).toContainText("Turn off");
  await expect(page.getByTestId("scheduled-row")).toContainText("end of sale");

  const toggle = page.getByRole("switch", { name: "Toggle in development" });
  await expect(toggle).toHaveAttribute("aria-checked", "false");
  const res = await request.post(`/api/v1/flags/${flagKey}/environments/development/schedule`, {
    headers: auth,
    data: { runAt: new Date(Date.now() + 1500).toISOString(), enabled: true },
  });
  expect(res.status()).toBe(201);
  await expect(page.getByRole("tab", { name: "Schedule (2)" })).toBeVisible();
  await expect(toggle).toHaveAttribute("aria-checked", "true"); // no reload
  await expect(page.getByTestId("finished-row")).toContainText("applied");
  await expect(page.getByTestId("scheduled-row")).toHaveCount(1);
});
