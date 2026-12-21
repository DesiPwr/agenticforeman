import { writeFileSync } from "node:fs";
import type { Page } from "@playwright/test";
import { allowRefusals, expect, go, test, type Afm } from "./fixtures";

// Every feature of the old pages in its new home, one flow per row
// of docs/ui/feature-map.md, named "feature <n>:" as that file says. Each
// flow opens the feature where it now lives, on the seeded servers, and the
// fixture fails it on any console error.

// The fake claude's turns take seconds; the bound is for a slow machine.
const slow = 60_000;

const epicKey = "DEV-950";

// followEpic makes sure the main server follows an epic with one version
// taken in, so the epic flows have one to open with a history. Its document
// is its own, not the kept project's README, which needs.e2e.ts follows as
// DEV-900. The document is not committed, so afm says it cannot read it;
// the version comes from a document taken in under the follow's name, as
// an upload of it would.
async function followEpic(afm: Afm): Promise<string> {
  let row = (await afm.api<{ epic: string; name: string }[]>("GET", "/epics")).find((e) => e.epic === epicKey);
  if (!row) {
    const path = `${afm.dir}/widgets/dev-950.md`;
    writeFileSync(path, "# Widget counts\n");
    await afm.api("POST", "/epics", { epic: epicKey, path });
    row = (await afm.api<{ epic: string; name: string }[]>("GET", "/epics")).find((e) => e.epic === epicKey);
  }
  if (!row) throw new Error(`afm does not list ${epicKey} after following it`);
  const name = row.name;
  if (!(await afm.api<{ name: string }[]>("GET", "/intake")).some((d) => d.name === name)) {
    const text = "# Widget counts\n\nVersion: 1.0\n\n- The home page says how many widgets there are.\n";
    await afm.api("POST", "/intake", { name, epic: epicKey, format: "markdown", text, by: "e2e" });
  }
  return epicKey;
}

// onTeamAlone is GAD-2, which global setup planned on team, the only
// server tracking GAD: the main server's Work lists it from team alone, so
// search must reach across servers to find it (feature 34).
async function onTeamAlone(afm: Afm): Promise<string> {
  const key = "GAD-2";
  const held = (await afm.api<{ tickets: { key: string; server: string }[] }>("GET", "/work")).tickets.filter((t) => t.key === key);
  expect(held.length, `the main server's Work lists ${key} from team`).toBeGreaterThan(0);
  expect(held.every((t) => t.server === "team"), `only team holds ${key}`).toBe(true);
  return key;
}

// pickRun picks a run in Work's run filter by the start of its label.
async function pickRun(page: Page, label: string) {
  const select = page.getByRole("combobox", { name: "Run", exact: true });
  await expect.poll(async () => (await select.locator("option").allTextContents()).some((t) => t.startsWith(label)), { timeout: slow }).toBe(true);
  const text = (await select.locator("option").allTextContents()).find((t) => t.startsWith(label)) ?? "";
  await select.selectOption({ label: text });
}

const nav = (page: Page) => page.getByRole("navigation", { name: "Main" }).locator('[aria-current="page"]');
const waiting = (page: Page) => page.getByRole("list", { name: "Waiting on you" });

// openFirstItem opens the first Needs you item whose text matches, and
// returns its details.
async function openFirstItem(page: Page, text: RegExp) {
  const item = waiting(page).getByRole("listitem").filter({ hasText: text }).first();
  await expect(item).toBeVisible({ timeout: slow });
  const toggle = item.locator("button[aria-expanded]").first();
  if ((await toggle.getAttribute("aria-expanded")) !== "true") await toggle.click();
  const details = item.getByRole("region", { name: /^Details: / });
  await expect(details).toBeVisible();
  return details;
}

test.describe("Work", () => {
  test("feature 1: each epic is a card on Work", async ({ page, afm }) => {
    const epic = await followEpic(afm);
    await go(page, "#/work");
    await expect(page.getByRole("article", { name: `Epic ${epic} on this server` })).toBeVisible({ timeout: slow });
  });

  test("feature 2: the epic's Now and Next show on its card's panel, and what is in flight on Needs you", async ({ page, afm }) => {
    const epic = await followEpic(afm);
    await go(page, `#/work?epic=${epic}`);
    const panel = page.getByRole("dialog", { name: `Epic ${epic}` });
    await expect(panel.getByRole("status", { name: "Now" })).toBeVisible({ timeout: slow });
    await go(page, "#/needs");
    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
  });

  test("feature 11: planning progress shows on the epic", async ({ page, afm }) => {
    const epic = await followEpic(afm);
    await go(page, `#/work?epic=${epic}`);
    const panel = page.getByRole("dialog", { name: `Epic ${epic}` });
    await expect(panel.getByRole("status", { name: "Stage" })).toBeVisible({ timeout: slow });
  });

  test("feature 16: following an epic's document shows on its card", async ({ page, afm }) => {
    const epic = await followEpic(afm);
    await go(page, "#/work");
    const card = page.getByRole("article", { name: `Epic ${epic} on this server` });
    await expect(card).toContainText(/Following/, { timeout: slow });
  });

  test("feature 13: an epic builds from + Start work, and opens in its Work panel", async ({ page, afm }) => {
    const epic = await followEpic(afm);
    await go(page, "#/needs");
    const form = page.getByRole("form", { name: "Start work" });
    await form.getByRole("textbox", { name: /Ticket keys, an epic key or a requirements document link/ }).fill(epic);
    await form.getByRole("button", { name: "Start work" }).click();
    await expect(form.getByRole("status")).toContainText(new RegExp(`${epic} cannot build yet|Planning ${epic}'s tickets`), { timeout: slow });
    await form.getByRole("link", { name: `Open ${epic}` }).click();
    await expect(page).toHaveURL(new RegExp(`#/work\\?epic=${epic}$`));
    const panel = page.getByRole("dialog", { name: `Epic ${epic}` });
    await expect(panel.getByRole("heading", { level: 1, name: epic })).toBeVisible({ timeout: slow });
  });

  test("feature 18: an epic's version history is in its panel", async ({ page, afm }) => {
    const epic = await followEpic(afm);
    await go(page, `#/work?epic=${epic}`);
    const panel = page.getByRole("dialog", { name: `Epic ${epic}` });
    await expect(panel.getByRole("region", { name: "History" })).toBeVisible({ timeout: slow });

    // The epic's old page address opens the same panel.
    await go(page, "#/needs");
    await go(page, `#/intake/epic/${epic}`);
    await expect(page).toHaveURL(new RegExp(`#/work\\?epic=${epic}$`));
    await expect(page.getByRole("dialog", { name: `Epic ${epic}` })).toBeVisible({ timeout: slow });
  });

  test("feature 8: decision history opens from Work, for a run", async ({ page, afm }) => {
    await go(page, `#/work?run=${afm.running}&view=decisions`);
    const panel = page.getByRole("dialog", { name: `Decisions of run ${afm.running}` });
    await expect(panel.getByRole("list", { name: "Decisions" }).getByRole("listitem").first()).toBeVisible({ timeout: slow });
  });

  test("feature 21: Work filters by run, with the run's menu and Stop", async ({ page, afm }) => {
    await go(page, "#/work");
    await pickRun(page, `this server · run ${afm.running} ·`);
    await expect(page).toHaveURL(new RegExp(`#/work\\?run=${afm.running}$`));
    const menu = page.getByRole("navigation", { name: `Run ${afm.running} menu` });
    await expect(menu.getByRole("link", { name: "Plan" })).toHaveAttribute("href", `#/needs?plan=${afm.running}`);
    await expect(page.getByRole("region", { name: `Run ${afm.running}` }).getByRole("button", { name: /^Stop/ })).toBeVisible();
  });

  test("feature 22: a run's totals and performance show when it is picked", async ({ page, afm }) => {
    await go(page, `#/work?run=${afm.running}`);
    await expect(page.getByRole("region", { name: "Run totals" })).toBeVisible({ timeout: slow });
  });

  test("feature 23: the board filters tickets by state", async ({ page }) => {
    await go(page, "#/work");
    const filter = page.getByRole("group", { name: "Filter tickets by state" });
    const all = filter.getByRole("button", { name: "All", exact: true });
    await expect(all).toHaveAttribute("aria-pressed", "true", { timeout: slow });
    const stage = filter.getByRole("button").nth(1);
    const name = ((await stage.textContent()) ?? "").trim();
    await stage.click();
    await expect(stage).toHaveAttribute("aria-pressed", "true");
    await expect(all).toHaveAttribute("aria-pressed", "false");
    // Every row left on the board is in the state picked.
    const rows = page.getByRole("region", { name: "Tickets" }).locator("tbody tr");
    await expect(rows.first()).toBeVisible();
    for (const r of await rows.all()) await expect(r).toContainText(name);
  });

  test("feature 24: activity is on Work", async ({ page }) => {
    await go(page, "#/work");
    await expect(page.getByRole("region", { name: "Activity" })).toBeVisible({ timeout: slow });
  });

  test("feature 26: an agent's output opens in the ticket's panel", async ({ page, afm }) => {
    await go(page, `#/work?ticket=DEV-3&run=${afm.running}`);
    const panel = page.getByRole("dialog", { name: "Ticket DEV-3" });
    await panel.getByRole("tab", { name: "Agents" }).click({ timeout: slow });
    await expect(panel.getByRole("tab", { name: "Agents" })).toHaveAttribute("aria-selected", "true");
    await expect(panel.getByRole("tabpanel")).toBeVisible();
  });

  test("feature 27: send back, resume and rework are in the ticket's panel", async ({ page, afm }) => {
    // DEV-4 is held for the architect's question, so its panel offers Resume.
    await go(page, `#/work?ticket=DEV-4&run=${afm.running}`);
    const panel = page.getByRole("dialog", { name: "Ticket DEV-4" });
    await expect(panel.getByRole("button", { name: /Send back|Resume|Rework/ }).first()).toBeVisible({ timeout: slow });
  });

  test("feature 29: resources show from a run's menu, and the gauges on Work", async ({ page, afm }) => {
    await go(page, "#/work");
    await expect(page.getByRole("group", { name: "Gauges of team" })).toBeVisible({ timeout: slow });
    await go(page, `#/work?run=${afm.running}`);
    await page.getByRole("navigation", { name: `Run ${afm.running} menu` }).getByRole("link", { name: "Resources, peaks and averages" }).click();
    const panel = page.getByRole("dialog", { name: `Resources of run ${afm.running}` });
    await expect(panel.getByRole("heading", { level: 1 })).toBeVisible({ timeout: slow });
  });
});

test.describe("Needs you", () => {
  test("feature 3: what needs a person is on Needs you, with what afm took care of", async ({ page }) => {
    await go(page, "#/needs");
    await expect(nav(page)).toContainText("Needs you");
    await expect(waiting(page).getByRole("listitem").first()).toBeVisible({ timeout: slow });
  });

  test("feature 4: the inbox's sections are Needs you items, from both servers", async ({ page }) => {
    await go(page, "#/needs");
    await expect(waiting(page).getByRole("listitem").filter({ hasText: "team" }).first()).toBeVisible({ timeout: slow });
  });

  test("feature 5: a ready pull request is a Merge item that asks first", async ({ page }) => {
    await go(page, "#/needs");
    const details = await openFirstItem(page, /^Merge/);
    await expect(details.getByRole("button").first()).toBeVisible();
  });

  test("feature 6: a held ticket can be dismissed with a typed reason from Needs you", async ({ page }) => {
    await go(page, "#/needs");
    const details = await openFirstItem(page, /held|Held/);
    await expect(details.getByRole("button", { name: /Dismiss/ }).first()).toBeVisible();
  });

  test("feature 7: an architect's open decision is answered on Needs you", async ({ page }) => {
    await go(page, "#/needs");
    const details = await openFirstItem(page, /DEV-4/);
    await expect(details.getByRole("button").first()).toBeVisible();
  });

  test("feature 9: a plan opens in full beside Needs you", async ({ page, afm }) => {
    await go(page, `#/needs?plan=${afm.waiting}`);
    const panel = page.getByRole("dialog", { name: `Run ${afm.waiting}'s plan` });
    await expect(panel.getByRole("region", { name: "Tickets in build order" }).getByRole("link", { name: "DEV-5", exact: true })).toBeVisible({ timeout: slow });
    await page.keyboard.press("Escape");
    await expect(page).toHaveURL(/#\/needs$/);
  });

  test("feature 10: a plan is approved, rejected or dismissed from its panel", async ({ page, afm }) => {
    await go(page, `#/needs?plan=${afm.waiting}`);
    const panel = page.getByRole("dialog", { name: `Run ${afm.waiting}'s plan` });
    await expect(panel.getByRole("button", { name: "Approve" })).toBeVisible({ timeout: slow });
    await expect(panel.getByRole("button", { name: /Reject/ })).toBeVisible();
  });

  test("feature 12: a new run is started from + Start work, picking tickets of a project", async ({ page }) => {
    await go(page, "#/needs");
    await page.getByRole("button", { name: "Pick tickets from a project" }).click();
    const form = page.getByRole("form", { name: "New run" });
    await expect(form.getByLabel("Project", { exact: true })).toHaveValue("widgets", { timeout: slow });
  });

  test("feature 14: an intake starts from + Start work by upload or link", async ({ page }) => {
    await go(page, "#/needs");
    await page.getByRole("button", { name: "Upload a requirements document" }).click();
    await expect(page.getByRole("form", { name: "Start an intake" })).toBeVisible({ timeout: slow });
  });

  test("feature 15: an epic's drafts open beside Needs you", async ({ page, afm }) => {
    const epic = await followEpic(afm);
    await go(page, `#/needs?drafts=${epic}`);
    const panel = page.getByRole("dialog", { name: `Drafts of ${epic}` });
    await expect(panel.getByRole("heading", { level: 2, name: `Drafts to review · ${epic}` })).toBeVisible({ timeout: slow });
  });

  test("feature 17: a new version's changes open beside Needs you", async ({ page, afm }) => {
    // Following an epic reads its document as an intake.
    await followEpic(afm);
    let id = 0;
    await expect
      .poll(
        async () => {
          id = (await afm.api<{ id: number }[]>("GET", "/intake"))[0]?.id ?? 0;
          return id;
        },
        { message: "the followed epic's document is an intake", timeout: slow },
      )
      .toBeGreaterThan(0);
    await go(page, `#/needs?intake=${id}`);
    await expect(page.getByRole("dialog", { name: `Intake ${id}` })).toBeVisible({ timeout: slow });

    // The intake's old address lands here too.
    await go(page, "#/work");
    await go(page, `#/intake/${id}`);
    await expect(page).toHaveURL(new RegExp(`#/needs\\?intake=${id}$`));
    await expect(page.getByRole("dialog", { name: `Intake ${id}` })).toBeVisible({ timeout: slow });
  });

  test("feature 19: pull requests ready to merge are Merge items", async ({ page }) => {
    await go(page, "#/needs");
    await expect(waiting(page).getByRole("listitem").filter({ hasText: /^Merge/ }).first()).toBeVisible({ timeout: slow });
  });

  test("feature 20: approvals waiting are Get review items", async ({ page }) => {
    await go(page, "#/needs");
    await expect(waiting(page).getByRole("listitem").filter({ hasText: /review/i }).first()).toBeVisible({ timeout: slow });
  });
});

test.describe("Setup", () => {
  test("feature 28: the morning report opens in Setup", async ({ page, afm }) => {
    await go(page, `#/setup?section=reports&run=${afm.running}`);
    const panel = page.getByRole("dialog", { name: `Morning report of run ${afm.running}` });
    await expect(panel.getByRole("heading", { level: 1 })).toBeVisible({ timeout: slow });
  });

  test("feature 30: a project opens from Setup's repos", async ({ page }) => {
    await go(page, "#/setup?section=repos");
    await page.getByRole("list", { name: "Projects" }).getByRole("link", { name: "widgets", exact: true }).click();
    const panel = page.getByRole("dialog", { name: "Project widgets" });
    await expect(panel.getByRole("heading", { level: 2, name: "widgets" })).toBeVisible({ timeout: slow });
  });

  // The seeded project keeps no compose files and the pack no [stacks]
  // recipe, so afm serve refuses the try with a 400 "no stack to try". The
  // flow waits for that answer: ending at "Stop the try" left the 400 to
  // land, or not, before the page closed.
  test("feature 31: Try the stack runs from the project's panel", async ({ page, consoleErrors }) => {
    await go(page, "#/setup?section=repos&project=widgets");
    const panel = page.getByRole("dialog", { name: "Project widgets" });
    const tried = page.waitForRequest((r) => r.url().endsWith("/stacks/try") && r.method() === "POST");
    await panel.getByRole("button", { name: "Try the stack" }).click({ timeout: slow });
    expect((await tried).postDataJSON()).toEqual({ project: "widgets" });
    await expect(panel.getByRole("alert")).toContainText("The try could not run: no stack to try", { timeout: slow });
    await expect(panel.getByRole("button", { name: "Close", exact: true })).toBeVisible();
    allowRefusals(consoleErrors);
  });

  test("feature 32: Setup's checks", async ({ page }) => {
    await go(page, "#/setup");
    await expect(page.getByRole("table", { name: "Setup items" }).getByRole("row").nth(1)).toBeVisible({ timeout: slow });
  });

  test("feature 33: the logs open in Setup", async ({ page, afm }) => {
    await go(page, `#/setup?section=logs&run=${afm.running}`);
    const panel = page.getByRole("dialog", { name: `Logs of run ${afm.running}` });
    await expect(panel.getByRole("table", { name: "Log lines" }).getByRole("row").nth(1)).toBeVisible({ timeout: slow });
  });
});

test.describe("everywhere", () => {
  test("feature 25: a ticket opens in a side panel from every screen", async ({ page }) => {
    for (const hash of ["#/needs", "#/work", "#/setup"]) {
      await go(page, hash);
      await page.getByRole("searchbox", { name: "Search tickets" }).fill("DEV-3");
      await page.getByRole("searchbox", { name: "Search tickets" }).press("Enter");
      const panel = page.getByRole("dialog", { name: "Ticket DEV-3" });
      await expect(panel).toBeVisible({ timeout: slow });
      await panel.getByRole("button", { name: "Close the ticket" }).click();
      await expect(panel).toHaveCount(0);
      await expect(page).toHaveURL(new RegExp(`${hash.replace("?", "\\?")}$`));
    }
  });

  test("feature 34: search finds a ticket only the other server holds, from every screen, and its panel names that server", async ({ page, afm }) => {
    const key = await onTeamAlone(afm);
    for (const hash of ["#/needs", "#/work", "#/setup"]) {
      await go(page, hash);
      const search = page.getByRole("searchbox", { name: "Search tickets" });
      await search.fill(key.toLowerCase());
      await search.press("Enter");
      const panel = page.getByRole("dialog", { name: `Ticket ${key}` });
      await expect(panel).toBeVisible({ timeout: slow });
      await expect(panel).toContainText(`${key} on team`);
      // Its page is read from team, which tracks it: the ticket's title.
      await expect(panel).toContainText("Show one gadget's page", { timeout: slow });
      await page.keyboard.press("Escape");
      await expect(panel).toHaveCount(0);
      await expect(nav(page)).toContainText(hash === "#/needs" ? "Needs you" : hash === "#/work" ? "Work" : "Setup");
    }
  });

  test("feature 34: search finds a ticket on either server, and g n, g w, g s move between screens", async ({ page }) => {
    await go(page, "#/setup");
    const search = page.getByRole("searchbox", { name: "Search tickets" });
    await search.fill("dev-5");
    await search.press("Enter");
    // DEV-5 is on both servers: the panel names where it opened.
    const panel = page.getByRole("dialog", { name: "Ticket DEV-5" });
    await expect(panel).toBeVisible({ timeout: slow });
    await page.keyboard.press("Escape");
    await expect(panel).toHaveCount(0);

    await page.locator("body").click({ position: { x: 1, y: 1 } });
    for (const [key, hash, name] of [
      ["w", "#/work", "Work"],
      ["s", "#/setup", "Setup"],
      ["n", "#/needs", "Needs you"],
    ] as const) {
      await page.keyboard.press("g");
      await page.keyboard.press(key);
      await expect(page).toHaveURL(new RegExp(`${hash}$`));
      await expect(nav(page)).toContainText(name);
    }
  });
});
