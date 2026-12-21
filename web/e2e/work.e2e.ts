import type { Locator, Page } from "@playwright/test";
import { expect, go, test, type Afm } from "./fixtures";

// The Work screen across the main server and "team", a second
// real afm serve it names in its servers.toml, with "gone" named but down.

interface WorkTicket {
  server: string;
  run: number;
  key: string;
  stage: string;
  waits?: string;
  why?: string;
}

interface Work {
  tickets: WorkTicket[];
}

const serverName = (s: string) => s || "this server";
const rowName = (t: WorkTicket) => `${t.key} on ${serverName(t.server)}, run ${t.run}`;

async function teamAPI<T>(afm: Afm, method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(afm.team.url + path, {
    method,
    headers: { Authorization: `Bearer ${afm.team.token}`, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await res.text();
  if (!res.ok) throw new Error(`team ${method} ${path}: ${res.status} ${text}`);
  return (text ? JSON.parse(text) : undefined) as T;
}

// teamRun plans DEV-1 and DEV-2 on team and approves the plan, as the
// operator does, so team's fake builder starts on them; it answers once
// the run is running.
async function teamRun(afm: Afm): Promise<number> {
  const before = new Set((await teamAPI<{ run: { id: number } }[]>(afm, "GET", "/runs")).map((s) => s.run.id));
  await teamAPI(afm, "POST", "/plans", {
    Mode: "make",
    ProjectName: "widgets",
    Tickets: ["DEV-1", "DEV-2"],
    Run: { ProjectName: "widgets", AllowDevBuild: true },
  });
  const made = (await teamAPI<{ run: { id: number } }[]>(afm, "GET", "/runs")).find((s) => !before.has(s.run.id));
  if (!made) throw new Error("planning DEV-1 and DEV-2 on team made no run");
  await teamAPI(afm, "POST", `/runs/${made.run.id}/plan/approve`, { by: "e2e" });
  await expect
    .poll(async () => (await teamAPI<{ run: { state: string } }>(afm, "GET", `/runs/${made.run.id}`)).run.state, { timeout: 60_000 })
    .toBe("running");
  return made.run.id;
}

const board = (page: Page): Locator => page.getByRole("region", { name: "Tickets" });

// expectEveryPart checks the side panel has every part of a ticket's page.
async function expectEveryPart(panel: Locator) {
  for (const tab of ["Timeline", "Agents", "CI", "Findings"]) {
    await panel.getByRole("tab", { name: tab }).click();
    await expect(panel.getByRole("tab", { name: tab })).toHaveAttribute("aria-selected", "true");
    await expect(panel.getByRole("tabpanel")).toBeVisible();
  }
  await expect(panel.getByRole("region", { name: "Cost, at API prices" })).toBeVisible();
  await expect(panel.getByRole("region", { name: "At a glance" })).toBeVisible();
}

test("the board lists tickets from both servers, each with what it waits on and why", async ({ page, afm }) => {
  await go(page, "#/work");
  await expect(page.getByRole("group", { name: "Gauges of team" })).toContainText("builders");
  await expect(page.getByRole("group", { name: "Gauges of gone" }).getByRole("alert")).toBeVisible();
  const work = await afm.api<Work>("GET", "/work");
  const servers = new Set(work.tickets.map((t) => t.server));
  expect([...servers].sort(), "tickets from this server and team").toEqual(["", "team"]);
  const waiting = work.tickets.filter((t) => t.why);
  expect(waiting.length, "some ticket waits, with why").toBeGreaterThan(0);
  for (const t of work.tickets) {
    const row = board(page).getByRole("row", { name: rowName(t) });
    await expect(row).toContainText(t.stage);
    if (t.why) await expect(row).toContainText(t.why);
  }
});

test("clicking a ticket on the board shows each step with its time, the slowest marked", async ({ page, afm }) => {
  await go(page, "#/work");
  const work = await afm.api<Work>("GET", "/work");
  const t = work.tickets.find((x) => x.server === "team");
  expect(t, "a team ticket on the board").toBeDefined();
  if (!t) return;
  const row = board(page).getByRole("row", { name: rowName(t) });
  await row.getByRole("button", { name: t.key, exact: true }).click();
  const steps = page.getByRole("list", { name: `Steps of ${t.key}` });
  await expect(steps.getByRole("listitem").first()).toHaveText(/^Plan \d+[smhd]/);
  const slowest = steps.locator("[data-slowest]");
  await expect(slowest).toHaveCount(1);
  await expect(slowest).toContainText("slowest");
});

test("a ticket opens in the side panel from the board, from a Needs you item and from search, with every part of its page", async ({ page, afm }) => {
  await go(page, "#/work");
  const work = await afm.api<Work>("GET", "/work");
  const t = work.tickets.find((x) => x.server === "team" && x.key === "DEV-3");
  expect(t, "team's DEV-3 on the board").toBeDefined();
  if (!t) return;
  await board(page).getByRole("button", { name: `Open ${rowName(t)} in the side panel` }).click();
  let panel = page.getByRole("dialog", { name: "Ticket DEV-3" });
  await expect(panel).toContainText(`DEV-3 on team, run ${t.run}`);
  await expectEveryPart(panel);
  await panel.getByRole("button", { name: "Close the ticket" }).click();
  await expect(panel).toHaveCount(0);

  // From a Needs you item, which took over the inbox.
  await go(page, "#/needs");
  const item = page.getByRole("list", { name: "Waiting on you" }).getByRole("listitem").filter({ hasText: /DEV-\d+/ }).first();
  const toggle = item.getByRole("button", { expanded: false }).first();
  await toggle.click();
  const open = item.getByRole("button", { name: /^Open DEV-\d+$/ }).first();
  const key = ((await open.textContent()) ?? "").replace(/^Open (\S+)$/, "$1");
  await open.click();
  panel = page.getByRole("dialog", { name: `Ticket ${key}` });
  await expectEveryPart(panel);
  await page.keyboard.press("Escape");
  await expect(panel).toHaveCount(0);

  await page.getByRole("searchbox", { name: "Search tickets" }).fill("dev-4");
  await page.getByRole("searchbox", { name: "Search tickets" }).press("Enter");
  panel = page.getByRole("dialog", { name: "Ticket DEV-4" });
  await expectEveryPart(panel);
  await expect(page).toHaveURL(/#\/needs$/);
});

test("activity updates live as team's fake builder works on a new run", async ({ page, afm }) => {
  await go(page, "#/work");
  const activity = page.getByRole("region", { name: "Activity" });
  await expect(activity).toBeVisible();
  const run = await teamRun(afm);
  // The page is not reloaded: the new run's lines arrive on their own, its
  // fake builder's among them, and its tickets join the board.
  await expect(activity.getByRole("listitem").filter({ hasText: "team" }).filter({ hasText: `Run ${run} started` })).toBeVisible({ timeout: 60_000 });
  await expect(
    activity.getByRole("listitem").filter({ hasText: "team" }).filter({ hasText: /DEV-[12]/ }).filter({ hasText: /builder: / }).first(),
  ).toBeVisible({ timeout: 60_000 });
  await expect(board(page).getByRole("row", { name: `DEV-1 on team, run ${run}` })).toBeVisible();
});

// teamHeldRun is team's seeded run, which DEV-4's open decision keeps
// running.
async function teamHeldRun(afm: Afm): Promise<WorkTicket | undefined> {
  const work = await afm.api<Work>("GET", "/work");
  return work.tickets.find((x) => x.server === "team" && x.key === "DEV-4" && x.stage === "held");
}

test("Stop run on the Work screen stops a running run on team", async ({ page, afm }) => {
  await go(page, "#/work");
  const held = await teamHeldRun(afm);
  expect(held, "team's DEV-4 held for its decision").toBeDefined();
  if (!held) return;
  expect((await teamAPI<{ run: { state: string } }>(afm, "GET", `/runs/${held.run}`)).run.state).toBe("running");
  await page.getByRole("combobox", { name: "Run" }).selectOption(`team/${held.run}`);
  const card = page.getByRole("region", { name: `Run ${held.run} on team` });
  await expect(page.getByRole("heading", { name: "Performance" })).toBeVisible();
  await card.getByRole("button", { name: "Stop run" }).click();
  await expect
    .poll(async () => (await teamAPI<{ run: { state: string } }>(afm, "GET", `/runs/${held.run}`)).run.state, { timeout: 60_000 })
    .toBe("stopped");
});

test("the side panel shows a team ticket's decision and resumes it on team, and sends back a ticket in review", async ({ page, afm }) => {
  await go(page, "#/work");
  const work = await afm.api<Work>("GET", "/work");
  const held = work.tickets.find((x) => x.server === "team" && x.key === "DEV-4" && x.stage === "held");
  // afm sends back only an open pull request in a live run. This server's
  // seeded run (internal/e2eseed) still runs with DEV-101 in review; team's
  // was interrupted when the earlier flows started runs there.
  const review = work.tickets.find((x) => x.server === "" && x.key === "DEV-101" && x.stage === "review");
  expect(held, "team's DEV-4 held for its decision").toBeDefined();
  expect(review, "this server's DEV-101 in review").toBeDefined();
  if (!held || !review) return;

  await board(page).getByRole("button", { name: `Open ${rowName(held)} in the side panel` }).click();
  let panel = page.getByRole("dialog", { name: "Ticket DEV-4" });
  await expect(panel.getByRole("heading", { name: "Waits for a decision" })).toBeVisible();
  await expect(panel).toContainText("acme/gadgets");
  await panel.getByRole("button", { name: /^Resume with a note/ }).click();
  await panel.getByLabel("Note for the builder").fill("e2e: build without the parser");
  await panel.getByRole("button", { name: "Resume", exact: true }).click();
  await panel.getByRole("button", { name: "Resume anyway" }).click();
  await expect(panel.getByRole("status")).toBeVisible();
  await expect
    .poll(async () => (await teamAPI<{ state: string }>(afm, "GET", `/tickets/DEV-4?run=${held.run}`)).state, { timeout: 30_000 })
    .not.toBe("held");
  await panel.getByRole("button", { name: "Close the ticket" }).click();

  await board(page).getByRole("button", { name: `Open ${rowName(review)} in the side panel` }).click();
  panel = page.getByRole("dialog", { name: `Ticket ${review.key}` });
  await panel.getByRole("button", { name: "Send back to builder" }).click();
  await panel.getByLabel("Note for the builder").fill("e2e: add a test");
  await panel.getByRole("button", { name: "Send back", exact: true }).click();
  await expect(panel.getByRole("status")).toContainText("Sent back");
});
