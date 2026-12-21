import type { Locator, Page } from "@playwright/test";
import { expect, go, test, type State } from "./fixtures";

// Each screen opens on the seeded server and shows its data; the fixture
// fails the test on any console error the page logged.
const screens: { name: string; hash: string; data: (p: Page) => Locator }[] = [
  { name: "Needs you", hash: "#/needs", data: (p) => p.getByRole("list", { name: "Waiting on you" }).getByRole("listitem").first() },
  { name: "Work", hash: "#/work", data: (p) => p.getByRole("group", { name: "Gauges of team" }) },
  { name: "Setup", hash: "#/setup", data: (p) => p.getByRole("table", { name: "Setup items" }).getByRole("row").nth(1) },
];

for (const s of screens) {
  test(`${s.name} loads with data and no console error`, async ({ page }) => {
    await go(page, s.hash);
    await expect(page.getByRole("navigation", { name: "Main" }).locator('[aria-current="page"]')).toContainText(s.name);
    await expect(s.data(page)).toBeVisible();
    // Calls that answer after the data shows can still fail; give them a
    // moment to, before the fixture reads the console.
    await page.waitForTimeout(1_000);
  });
}

// Every old page's address lands on the new home of what it showed
// (docs/ui/feature-map.md), with what it showed there.
const moved: { old: (s: State) => string; to: (s: State) => RegExp; screen: string; shows: (p: Page, s: State) => Locator }[] = [
  { old: () => "#/home", to: () => /#\/needs$/, screen: "Needs you", shows: (p) => p.getByRole("heading", { level: 1 }) },
  { old: () => "#/inbox", to: () => /#\/needs$/, screen: "Needs you", shows: (p) => p.getByRole("list", { name: "Waiting on you" }) },
  { old: () => "#/plans", to: () => /#\/needs$/, screen: "Needs you", shows: (p) => p.getByRole("list", { name: "Waiting on you" }) },
  {
    old: (s) => `#/plans/${s.waiting}`,
    to: (s) => new RegExp(`#/needs\\?plan=${s.waiting}$`),
    screen: "Needs you",
    shows: (p, s) => p.getByRole("dialog", { name: `Run ${s.waiting}'s plan` }),
  },
  { old: () => "#/runs", to: () => /#\/work$/, screen: "Work", shows: (p) => p.getByRole("region", { name: "Tickets" }) },
  {
    old: (s) => `#/runs/${s.running}`,
    to: (s) => new RegExp(`#/work\\?run=${s.running}$`),
    screen: "Work",
    shows: (p, s) => p.getByRole("region", { name: `Run ${s.running}` }),
  },
  {
    old: (s) => `#/tickets/DEV-3?run=${s.running}`,
    to: (s) => new RegExp(`#/work\\?ticket=DEV-3&run=${s.running}$`),
    screen: "Work",
    shows: (p) => p.getByRole("dialog", { name: "Ticket DEV-3" }),
  },
  {
    old: (s) => `#/decisions?run=${s.running}`,
    to: (s) => new RegExp(`#/work\\?run=${s.running}&view=decisions$`),
    screen: "Work",
    shows: (p, s) => p.getByRole("dialog", { name: `Decisions of run ${s.running}` }),
  },
  {
    old: (s) => `#/resources?run=${s.running}`,
    to: (s) => new RegExp(`#/work\\?run=${s.running}&view=resources$`),
    screen: "Work",
    shows: (p, s) => p.getByRole("dialog", { name: `Resources of run ${s.running}` }),
  },
  { old: () => "#/intake", to: () => /#\/work\?view=epics$/, screen: "Work", shows: (p) => p.getByRole("region", { name: "Tickets" }) },
  { old: () => "#/intake/history", to: () => /#\/work\?view=epics$/, screen: "Work", shows: (p) => p.getByRole("region", { name: "Tickets" }) },
  // An epic's and an intake's old addresses are in features.e2e.ts, beside
  // the flows that make an epic to open.
  {
    old: (s) => `#/reports?run=${s.running}`,
    to: (s) => new RegExp(`#/setup\\?section=reports&run=${s.running}$`),
    screen: "Setup",
    shows: (p, s) => p.getByRole("dialog", { name: `Morning report of run ${s.running}` }),
  },
  {
    old: (s) => `#/logs?run=${s.running}`,
    to: (s) => new RegExp(`#/setup\\?section=logs&run=${s.running}$`),
    screen: "Setup",
    shows: (p, s) => p.getByRole("dialog", { name: `Logs of run ${s.running}` }),
  },
  { old: () => "#/projects", to: () => /#\/setup\?section=repos$/, screen: "Setup", shows: (p) => p.getByRole("list", { name: "Projects" }) },
  {
    old: () => "#/projects/widgets",
    to: () => /#\/setup\?section=repos&project=widgets$/,
    screen: "Setup",
    shows: (p) => p.getByRole("dialog", { name: "Project widgets" }),
  },
  {
    old: () => "#/projects?new=acme/gadgets",
    to: () => /#\/setup\?section=repos&add=acme%2Fgadgets$/,
    screen: "Setup",
    shows: (p) => p.getByRole("list", { name: "Projects" }),
  },
];

for (const m of moved) {
  test(`the old address ${m.old({ running: 1, waiting: 2 } as State).replace(/\d+/g, "N")} opens ${m.screen}`, async ({ page, afm }) => {
    await go(page, m.old(afm));
    await expect(page).toHaveURL(m.to(afm));
    await expect(page.getByRole("navigation", { name: "Main" }).locator('[aria-current="page"]')).toContainText(m.screen);
    await expect(m.shows(page, afm)).toBeVisible({ timeout: 30_000 });
    // Going back does not land on the old address again: it was replaced.
    expect(await page.evaluate(() => window.location.hash)).not.toBe(m.old(afm));
  });
}
