import { readFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import type { Locator, Page } from "@playwright/test";
import { expect, go, test, type Afm } from "./fixtures";

// Needs you: the operator feed of the main server and "team",
// opened and acted on in place through the main server's UI, against both
// real servers, and each action's effect read back from the server that
// holds it.

interface FeedOption {
  id: string;
  label: string;
  recommended?: boolean;
  text: string;
  undo: boolean;
}

interface FeedItem {
  id: string;
  server: string;
  kind: string;
  title: string;
  run?: number;
  ticket?: string;
  pr?: number;
  decision?: number;
  options: FeedOption[];
}

interface Feed {
  items: FeedItem[];
  undo_seconds: number;
}

interface Decision {
  answer?: number;
  note?: string;
}

const feed = (afm: Afm) => afm.api<Feed>("GET", "/feed");

async function team<T>(afm: Afm, method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(afm.team.url + path, {
    method,
    headers: { Authorization: `Bearer ${afm.team.token}`, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!res.ok) throw new Error(`team ${method} ${path}: ${res.status} ${await res.text()}`);
  return (await res.json()) as T;
}

const escape = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
const waitingOn = (page: Page) => page.getByRole("list", { name: "Waiting on you" });
const lastAction = (page: Page) => page.getByRole("status", { name: "Last action" });
const has = async (afm: Afm, it: FeedItem) => (await feed(afm)).items.some((x) => x.server === it.server && x.id === it.id);

// row is an item's row on the screen, by its exact title and server:
// hasText would match case-insensitively inside other titles.
function row(page: Page, it: FeedItem): Locator {
  const server = it.server === "" ? "This server" : it.server;
  return waitingOn(page)
    .getByRole("listitem")
    .filter({ has: page.getByText(it.title, { exact: true }) })
    .filter({ has: page.getByText(server, { exact: true }) })
    .first();
}

// openItem opens an item in place and answers its details region.
async function openItem(page: Page, it: FeedItem): Promise<Locator> {
  const r = row(page, it);
  const button = r.getByRole("button", { name: new RegExp(`^${escape(it.title)}`) });
  if ((await button.getAttribute("aria-expanded")) !== "true") await button.click();
  const region = r.getByRole("region", { name: `Details: ${it.title}` });
  await expect(region).toBeVisible();
  return region;
}

const optionButton = (region: Locator, o: FeedOption) =>
  region.getByRole("button", { name: o.recommended ? `${o.label}, recommended` : o.label, exact: true });

// findItem waits for an item the feed has, as some come from reads the
// servers make in the background.
async function findItem(afm: Afm, match: (it: FeedItem) => boolean, what: string): Promise<FeedItem> {
  let found: FeedItem | undefined;
  await expect
    .poll(
      async () => {
        found = (await feed(afm)).items.find(match);
        return Boolean(found);
      },
      { message: what, timeout: 60_000 },
    )
    .toBe(true);
  return found as FeedItem;
}

// take answers an item with option o and the typed text, and waits out its
// undo window, so the server has taken it.
async function take(page: Page, afm: Afm, it: FeedItem, o: FeedOption, text = "") {
  const region = await openItem(page, it);
  if (text) await region.getByRole("textbox", { name: /Your answer/ }).fill(text);
  await optionButton(region, o).click();
  await expect(lastAction(page)).toContainText(it.title);
  if (o.undo) await expect(lastAction(page).getByRole("button", { name: "Undo" })).toBeVisible();
}

const settled = async (afm: Afm) => sleep(((await feed(afm)).undo_seconds + 2) * 1000);

test("opens on Needs you, its heading and the menu counting the feed's items", async ({ page, afm }) => {
  for (let tries = 0; ; tries++) {
    const n = (await feed(afm)).items.length;
    await page.goto(afm.url + "/");
    const heading = page.getByRole("heading", { level: 1 });
    const menu = page.getByRole("navigation", { name: "Main" }).getByRole("link").first();
    try {
      await expect(heading).toHaveText(n === 0 ? "All clear" : `${n} ${n === 1 ? "thing needs" : "things need"} you`, { timeout: 5_000 });
      await expect(menu).toHaveAccessibleName(n === 0 ? "Needs you" : `Needs you, ${n} item${n === 1 ? "" : "s"}`, { timeout: 5_000 });
      await expect(menu).toHaveAttribute("aria-current", "page");
      return;
    } catch (err) {
      // Runs move on while the page reads; read again once they settle.
      if (tries > 10 || (await feed(afm)).items.length === n) throw err;
    }
  }
});

test("every kind of item opens in place with its kind, why, what it unblocks, its server and its options", async ({ page, afm }) => {
  await findItem(afm, (it) => it.kind === "connection", "the down server's item");
  // The seeded stuck draft (this server) and cancelled staging base (team)
  // come from GitHub reads in the background.
  await findItem(afm, (it) => it.kind === "stuck" && it.ticket === "DEV-110", "DEV-110's stuck draft");
  await findItem(afm, (it) => it.kind === "base_cancelled", "the cancelled staging base");
  const kinds = [...new Map((await feed(afm)).items.map((it) => [it.kind, it])).values()];
  expect(kinds.map((it) => it.kind)).toEqual(expect.arrayContaining(["stuck", "base_cancelled"]));
  await go(page, "#/needs");
  for (const it of kinds) {
    const r = row(page, it);
    await expect(r).toContainText("Unblocks");
    await expect(r).toContainText(it.server === "" ? "This server" : it.server);
    const region = await openItem(page, it);
    for (const o of it.options) await expect(optionButton(region, o)).toBeVisible();
  }
});

// Before the decisions below are answered, which may release a held ticket.
test("a held ticket dismissed with a typed reason leaves the feed", async ({ page, afm }) => {
  const it = await findItem(afm, (x) => x.kind === "held" && x.options.some((o) => o.id === "dismiss"), "a held ticket");
  await go(page, "#/needs");
  const region = await openItem(page, it);
  await expect(region.getByRole("button", { name: "Resume", exact: true })).toBeVisible();
  await take(page, afm, it, it.options.find((o) => o.id === "dismiss") as FeedOption, "e2e: not in this release");
  await settled(afm);
  await expect(lastAction(page)).toContainText(`Done: Dismiss: ${it.title}`);
  expect(await has(afm, it)).toBe(false);
});

test("asking someone to approve a pull request asks for their login, confirms, and asks GitHub", async ({ page, afm }) => {
  const it = await findItem(afm, (x) => x.server === "" && x.kind === "review", "a pull request waiting on approval");
  await go(page, "#/needs");
  const region = await openItem(page, it);
  const ask = region.getByRole("button", { name: "Ask someone to approve it", exact: true });
  await ask.click();
  await expect(region.getByRole("alert")).toContainText("Write your answer first");
  await region.getByRole("textbox", { name: "Your answer" }).fill("ann");
  await ask.click();
  const confirm = region.getByRole("alertdialog");
  await expect(confirm).toContainText("This cannot be undone.");
  await confirm.getByRole("button", { name: "Confirm Ask someone to approve it" }).click();
  await expect(lastAction(page)).toContainText(`asked ann to approve ${it.ticket}'s pull request`);
  // The fake gh logs every call: afm asked GitHub for ann's review.
  const calls = readFileSync(join(afm.dir, "calls.jsonl"), "utf8");
  expect(calls).toContain(JSON.stringify(["pr", "edit", String(it.pr)]).slice(1, -1));
  expect(calls).toContain('"--add-reviewer","ann"');
});

test("a decision answered with its recommended option and a typed answer reaches team, which records both", async ({ page, afm }) => {
  // The decision seeded for answering, not DEV-4's, which keeps team's
  // run running for the Work screen's flows.
  const it = await findItem(
    afm,
    (x) => x.server === "team" && x.kind === "decision" && x.title === "Which widget size is the default?" && x.options.some((o) => o.recommended),
    "team's seeded decision",
  );
  const o = it.options.find((x) => x.recommended) as FeedOption;
  await go(page, "#/needs");
  await take(page, afm, it, o, "e2e: as recommended");
  await expect
    .poll(async () => team<Decision>(afm, "GET", `/decisions/${it.decision}`), { timeout: 60_000 })
    .toMatchObject({ answer: Number(o.id), note: "e2e: as recommended" });
});

test("a decision answered with the option afm does not recommend, and a typed answer, is recorded as that option", async ({ page, afm }) => {
  const it = await findItem(afm, (x) => x.server === "" && x.kind === "decision" && x.title === "Which widget size is the default?", "the seeded decision");
  const o = it.options.find((x) => !x.recommended) as FeedOption;
  await go(page, "#/needs");
  await take(page, afm, it, o, "e2e: large suits the page better");
  await settled(afm);
  await expect(lastAction(page)).toContainText(`Done: ${o.label}`);
  expect(await afm.api<Decision>("GET", `/decisions/${it.decision}`)).toMatchObject({ answer: Number(o.id), note: "e2e: large suits the page better" });
  expect(await has(afm, it)).toBe(false);
});

test("a typed reply goes to the agent that wrote, and the item leaves the feed", async ({ page, afm }) => {
  const it = await findItem(afm, (x) => x.server === "" && x.kind === "message", "the architect's message");
  await go(page, "#/needs");
  const region = await openItem(page, it);
  await region.getByRole("button", { name: "Reply", exact: true }).click();
  await expect(region.getByRole("alert")).toContainText("Write your answer first");
  await take(page, afm, it, it.options[0] as FeedOption, "e2e: noted, keep going");
  await settled(afm);
  await expect(lastAction(page)).toContainText("Done: Reply");
  expect(await has(afm, it)).toBe(false);
});

test("a reply afm cannot deliver comes back, and the bar says so", async ({ page, afm }) => {
  // The seeded builder of DEV-101 has no turn running, so afm refuses to
  // send to it once the undo window passes.
  const it = await findItem(afm, (x) => x.server === "" && x.kind === "question", "the builder's question");
  await go(page, "#/needs");
  await take(page, afm, it, it.options[0] as FeedOption, "e2e: small");
  await settled(afm);
  await expect(lastAction(page)).toContainText("afm could not take it");
  expect(await has(afm, it)).toBe(true);
});

test("an answer applied by hand leaves the feed", async ({ page, afm }) => {
  const applied = await findItem(afm, (x) => x.server === "" && x.kind === "answer_not_applied", "an answer not applied");
  await go(page, "#/needs");
  await take(page, afm, applied, applied.options[0] as FeedOption, "e2e: kept the sizes by hand");
  await settled(afm);
  await expect(lastAction(page)).toContainText("Done: I applied it by hand");
  expect(await has(afm, applied)).toBe(false);
});

test("resuming a stalled ticket puts it back in the queue, and the bar says it was done", async ({ page, afm }) => {
  // DEV-103 stalled in the seeded run, which runs; it is in the file
  // tracker, so afm moves it back to ready and keeps it for the next build.
  const stalled = await findItem(afm, (x) => x.server === "" && x.kind === "stalled" && x.ticket === "DEV-103", "DEV-103 stalled");
  await go(page, "#/needs");
  await take(page, afm, stalled, stalled.options.find((o) => o.id === "resume") as FeedOption, "e2e: try again");
  await settled(afm);
  await expect(lastAction(page)).toContainText(`Done: Resume: ${stalled.title}`);
  expect(await has(afm, stalled)).toBe(false);
  expect((await afm.api<{ state: string }>("GET", `/tickets/DEV-103?run=${stalled.run}`)).state).toBe("resumed");
});

test("reclaiming disk asks first, as it cannot be undone, and says what it removed", async ({ page, afm }) => {
  const disk = await findItem(afm, (x) => x.server === "" && x.kind === "disk", "the low disk item");
  await go(page, "#/needs");
  const region = await openItem(page, disk);
  await region.getByRole("button", { name: "Reclaim finished sandboxes" }).click();
  await region.getByRole("alertdialog").getByRole("button", { name: "Confirm Reclaim finished sandboxes" }).click();
  await expect(lastAction(page)).toContainText(/nothing to clean up|removed leftovers of/, { timeout: 60_000 });
  await expect(lastAction(page).getByRole("button", { name: "Undo" })).toHaveCount(0);
});

test("undo puts an action back: a dismissed plan still waits, and its full plan opens in a side panel", async ({ page, afm }) => {
  const it = await findItem(afm, (x) => x.server === "" && x.kind === "plan", "a plan of this server");
  await go(page, "#/needs");
  const region = await openItem(page, it);
  await expect(region).toContainText(/up to \d+ build at once/);
  await expect(region).toContainText("Longest chain:");
  await expect(region).toContainText("Expected peak of builders:");
  await expect(region).toContainText("Plans always wait for your approval.");
  await region.getByRole("button", { name: "Open the full plan" }).click();
  const panel = page.getByRole("dialog", { name: `Run ${it.run}'s plan` });
  // The full plan is the plan page itself now, its tickets a table.
  await expect(panel.getByRole("region", { name: "Tickets in build order" })).toBeVisible();
  await expect(page).toHaveURL(new RegExp(`#/needs\\?plan=${it.run}$`));
  await page.keyboard.press("Escape");
  await expect(panel).toHaveCount(0);

  await take(page, afm, it, it.options.find((o) => o.id === "dismiss") as FeedOption, "e2e: undone at once");
  await lastAction(page).getByRole("button", { name: "Undo" }).click();
  await expect(lastAction(page)).toContainText("Undone");
  await expect(row(page, it)).toBeVisible();
  await settled(afm);
  expect((await afm.api<{ state: string }>("GET", `/runs/${it.run}/plan`)).state).toBe("waiting");
});

test("approving a plan from Needs you starts its run once the undo window passes", async ({ page, afm }) => {
  // A plan on team that may start a run from this build, as a person's
  // plan would from a release.
  const before = new Set((await team<{ run: { id: number } }[]>(afm, "GET", "/runs")).map((s) => s.run.id));
  await team(afm, "POST", "/plans", { Mode: "make", ProjectName: "widgets", Tickets: ["DEV-1"], Run: { ProjectName: "widgets", AllowDevBuild: true } });
  const made = (await team<{ run: { id: number } }[]>(afm, "GET", "/runs")).find((s) => !before.has(s.run.id));
  expect(made, "team made a plan").toBeDefined();
  const it = await findItem(afm, (x) => x.server === "team" && x.kind === "plan" && x.run === made?.run.id, "team's new plan in the feed");
  await go(page, "#/needs");
  await take(page, afm, it, it.options.find((o) => o.id === "approve") as FeedOption);
  await expect
    .poll(async () => (await team<{ run: { state: string } }>(afm, "GET", `/runs/${made?.run.id}`)).run.state, { timeout: 90_000 })
    .not.toBe("planned");
});

test("a ready pull request is a Merge item that asks first, then merges it, and Merging on their own says why others wait", async ({ page, afm }) => {
  // DEV-109, alone in acme/gizmos: DEV-101 stays open for the Work screen's
  // flows, which send it back to its builder.
  const it = await findItem(afm, (x) => x.server === "" && x.kind === "merge" && x.ticket === "DEV-109", "DEV-109's Merge item");
  await go(page, "#/needs");
  await expect(page.getByRole("region", { name: "Merging on their own" })).toContainText("afm never merges on its own");
  const region = await openItem(page, it);
  await region.getByRole("button", { name: "Merge, recommended" }).click();
  let confirm = region.getByRole("alertdialog");
  await expect(confirm).toContainText("This cannot be undone.");
  await expect(confirm.getByRole("button", { name: "Confirm Merge" })).toBeFocused();
  await confirm.getByRole("button", { name: "Cancel" }).click();
  await expect(confirm).toHaveCount(0);

  await region.getByRole("button", { name: "Merge, recommended" }).click();
  confirm = region.getByRole("alertdialog");
  await confirm.getByRole("button", { name: "Confirm Merge" }).click();
  await expect(lastAction(page)).toContainText("merged DEV-109's pull request #109", { timeout: 60_000 });
  await expect(lastAction(page).getByRole("button", { name: "Undo" })).toHaveCount(0);
  await expect.poll(async () => has(afm, it), { timeout: 30_000 }).toBe(false);
});

test("a circular wait merges ahead of its order with a typed why, after a confirm", async ({ page, afm }) => {
  const it = await findItem(afm, (x) => x.server === "" && x.kind === "circular" && x.ticket === "DEV-107", "DEV-107's circular wait");
  await go(page, "#/needs");
  const region = await openItem(page, it);
  const ahead = region.getByRole("button", { name: "Merge ahead of order", exact: true });
  await ahead.click();
  await expect(region.getByRole("alert")).toContainText("Write your answer first");
  await region.getByRole("textbox", { name: "Your answer" }).fill("e2e: DEV-108 needs it first");
  await ahead.click();
  const confirm = region.getByRole("alertdialog");
  await expect(confirm).toContainText("This cannot be undone.");
  await confirm.getByRole("button", { name: "Confirm Merge ahead of order" }).click();
  await expect(lastAction(page)).toContainText("Merged DEV-107's pull request #107 ahead of its order", { timeout: 60_000 });
  await expect(lastAction(page).getByRole("button", { name: "Undo" })).toHaveCount(0);
  // afm asked GitHub to merge it, and it leaves the feed.
  const calls = readFileSync(join(afm.dir, "calls.jsonl"), "utf8");
  expect(calls).toContain(`repos/acme/widgets/pulls/107/merge`);
  await expect.poll(async () => has(afm, it), { timeout: 30_000 }).toBe(false);
});

test("+ Start work plans ticket keys, follows a document as its epic, and reads an epic from its key", async ({ page, afm }) => {
  await go(page, "#/needs");
  const form = page.getByRole("form", { name: "Start work" });
  const box = form.getByRole("textbox", { name: /Ticket keys, an epic key or a requirements document link/ });
  const before = new Set((await afm.api<{ run: { id: number } }[]>("GET", "/runs")).map((s) => s.run.id));
  await box.fill("DEV-1, DEV-2");
  await form.getByRole("button", { name: "Start work" }).click();
  await expect(form.getByRole("status")).toContainText("Planned DEV-1, DEV-2", { timeout: 60_000 });
  const made = (await afm.api<{ run: { id: number } }[]>("GET", "/runs")).find((s) => !before.has(s.run.id));
  await findItem(afm, (x) => x.server === "" && x.kind === "plan" && x.run === made?.run.id, "the new plan waits on Needs you");

  // The kept project's clone is a git working copy on the server's machine.
  await box.fill(`DEV-900 ${afm.dir}/widgets/README.md`);
  await form.getByRole("button", { name: "Start work" }).click();
  await expect(form.getByRole("status")).toContainText("Following", { timeout: 60_000 });
  await expect.poll(async () => (await afm.api<{ epic: string }[]>("GET", "/epics")).some((e) => e.epic === "DEV-900")).toBe(true);

  // Its drafts are not created yet, so it says so instead of asking afm to
  // build what it would refuse.
  await box.fill("DEV-900");
  await form.getByRole("button", { name: "Start work" }).click();
  await expect(form.getByRole("status")).toContainText(/DEV-900 cannot build yet|Planning DEV-900's tickets/, { timeout: 60_000 });
  await expect(form.getByRole("link", { name: "Open DEV-900" })).toHaveAttribute("href", "#/work?epic=DEV-900");

  // A document link always comes with its epic's key: one on its own is
  // refused, saying to add it, and afm makes no epic.
  const epics = (await afm.api<{ epic: string }[]>("GET", "/epics")).length;
  await box.fill(`${afm.dir}/widgets/README.md`);
  await form.getByRole("button", { name: "Start work" }).click();
  await expect(form.getByRole("alert")).toContainText("A document link needs the key of the epic it is for: add the epic key");
  expect((await afm.api<{ epic: string }[]>("GET", "/epics")).length).toBe(epics);
});

test("+ Start work starts keys on the server whose project tracks their team, and says which", async ({ page, afm }) => {
  // Only team keeps a project tracking GAD (gadgets, with its own pack).
  const before = new Set((await team<{ run: { id: number } }[]>(afm, "GET", "/runs")).map((s) => s.run.id));
  await go(page, "#/needs");
  const form = page.getByRole("form", { name: "Start work" });
  await form.getByRole("textbox", { name: /Ticket keys, an epic key or a requirements document link/ }).fill("GAD-1");
  await form.getByRole("button", { name: "Start work" }).click();
  await expect(form.getByRole("status")).toContainText("Started on team: Planned GAD-1", { timeout: 60_000 });
  const made = (await team<{ run: { id: number } }[]>(afm, "GET", "/runs")).find((s) => !before.has(s.run.id));
  expect(made, "team made a run for GAD-1's plan").toBeDefined();
  await findItem(afm, (x) => x.server === "team" && x.kind === "plan" && x.run === made?.run.id, "GAD-1's plan waits on Needs you, from team");
});

test("server buttons show with two servers and filter the items; one server shows none", async ({ page, afm, browser }) => {
  await go(page, "#/needs");
  const servers = page.getByRole("group", { name: "Servers" });
  await servers.getByRole("button", { name: "team" }).click();
  await expect(servers.getByRole("button", { name: "team" })).toHaveAttribute("aria-pressed", "true");
  const rows = waitingOn(page).getByRole("listitem");
  await expect(rows.first()).toBeVisible();
  for (const r of await rows.all()) await expect(r).toContainText("team");

  // team names no other server.
  const own = await browser.newPage();
  const { url } = await team<{ url: string }>(afm, "POST", "/ui/sign-in-links", { by: "e2e" });
  await own.goto(url);
  await expect(own.getByRole("heading", { level: 1 })).toHaveText(/need|All clear/);
  await expect(own.getByRole("list", { name: "Waiting on you" })).toBeVisible();
  await expect(own.getByRole("group", { name: "Servers" })).toHaveCount(0);
  await own.close();
});

test("with nothing waiting the screen says all clear and that the tab can be closed", async ({ context }) => {
  // Both seeded servers always hold items, so this flow starts a throwaway
  // afm serve of its own that nothing has been seeded into, and signs a
  // page into it: the feed is the real server's, and empty.
  test.setTimeout(120_000);
  // The harness is an ES module, which Playwright's compiled tests load
  // only by import().
  const { start } = await import("./harness/server.mjs");
  const empty = await start();
  try {
    const feed = await empty.api("GET", "/feed");
    expect(feed.items, "the throwaway server has nothing waiting").toEqual([]);
    const page = await context.newPage();
    await page.goto(await empty.signInURL());
    await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible();
    await go(page, "#/needs");
    await expect(page.getByRole("heading", { level: 1, name: "All clear" })).toBeVisible();
    await expect(page.getByText(/Nothing needs you\. You can close this tab/)).toBeVisible();
    await page.close();
  } finally {
    await empty.stop();
  }
});

test("the whole screen is worked with the keyboard alone: reach an item, open it, type an answer and take an option", async ({ page, afm }) => {
  const it = await findItem(afm, (x) => x.server === "" && x.kind === "tracker", "the stopped tracker filing");
  await go(page, "#/needs");
  await expect(waitingOn(page)).toBeVisible();
  const focusedName = () => page.evaluate(() => (document.activeElement as HTMLElement | null)?.textContent ?? "");
  const tabTo = async (what: string, match: (name: string) => boolean) => {
    for (let i = 0; i < 200; i++) {
      await page.keyboard.press("Tab");
      if (match(await focusedName())) return;
    }
    throw new Error(`Tab never reached ${what}`);
  };
  await tabTo("the tracker item", (n) => n.startsWith(it.title));
  const outline = await page.evaluate(() => getComputedStyle(document.activeElement as Element).outlineStyle);
  expect(outline, "the focused item shows a focus ring").not.toBe("none");
  await page.keyboard.press("Enter");
  await expect(page.locator(":focus")).toHaveAttribute("aria-expanded", "true");
  await page.keyboard.press("Tab");
  await expect(page.locator(":focus")).toHaveAccessibleName("Your answer");
  await page.keyboard.type("e2e: file again");
  await tabTo("Dismiss", (n) => n === "Dismiss");
  await page.keyboard.press("Enter");
  await expect(lastAction(page)).toContainText(`Dismiss: ${it.title}`);
  await settled(afm);
  expect(await has(afm, it)).toBe(false);
  // Every control on the screen has a name.
  const unnamed = await page.evaluate(() =>
    [...document.querySelectorAll("main button, main input, main textarea, main a")]
      .filter((el) => !(el.getAttribute("aria-label") || el.textContent?.trim() || (el.id && document.querySelector(`label[for="${el.id}"]`))))
      .map((el) => el.outerHTML.slice(0, 80)),
  );
  expect(unnamed).toEqual([]);
});

test("the screen is usable at phone width", async ({ page, afm }) => {
  const it = await findItem(afm, (x) => x.kind === "plan" && x.server === "", "a plan");
  await page.setViewportSize({ width: 390, height: 844 });
  await go(page, "#/needs");
  await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
  const region = await openItem(page, it);
  await expect(region.getByRole("button", { name: "Approve, recommended" })).toBeVisible();
  const wide = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  expect(wide, "nothing runs off the side").toBeLessThanOrEqual(0);
});
