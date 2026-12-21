import { existsSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import type { BrowserContext, Locator, Page } from "@playwright/test";
import { allowRefusals, expect, go, test, type Afm } from "./fixtures";

// The daily paths: what an operator does every day that the
// shared servers only render. Each flow starts a throwaway afm serve of its
// own, seeded with one scenario (internal/e2eseed's SeedScenario) and with
// what GitHub says set by the flow, so it can change GitHub under afm and
// leave nothing behind for the other flows.

interface FeedOption {
  id: string;
  label: string;
  recommended?: boolean;
  undo: boolean;
}

interface FeedItem {
  id: string;
  server: string;
  kind: string;
  title: string;
  details: string;
  run?: number;
  ticket?: string;
  pr?: number;
  options: FeedOption[];
}

interface Feed {
  items: FeedItem[];
  merging: { ticket?: string; waits: string; why: string }[];
  undo_seconds: number;
}

// Own is a throwaway server, as harness/server.mjs's Server is.
interface Own {
  dir: string;
  home: string;
  api<T = unknown>(method: string, path: string, body?: unknown): Promise<T>;
  signInURL(): Promise<string>;
  seed(seeder: string, scenario: string, repo?: string): void;
  setGitHub(github: unknown): void;
  calls(): { bin: string; args: string[] }[];
  plan(keys: string[], o?: { allowDevBuild?: boolean }): Promise<{ id: number }>;
  stop(): Promise<void>;
}

type Answers = Record<string, unknown>;

interface Harness {
  start(o?: { github?: unknown; branches?: string[]; builderTools?: string[] }): Promise<Own>;
  pull(n: number, merged: boolean, repo?: string): Answers;
  greenRepo(repo: string): Answers;
  greenPull(n: number, repo?: string): Answers;
  githubRepo: string;
}

// The harness is an ES module, which Playwright's compiled tests load only
// by import().
const harness = async () => (await import("./harness/server.mjs")) as unknown as Harness;

// own starts a server of its own with opts and signs a new page into it.
async function own(context: BrowserContext, opts: Parameters<Harness["start"]>[0] = {}): Promise<{ server: Own; page: Page }> {
  const server = await (await harness()).start(opts);
  try {
    const page = await context.newPage();
    await page.goto(await server.signInURL());
    await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible();
    return { server, page };
  } catch (err) {
    await server.stop();
    throw err;
  }
}

// close closes a flow's page before its server, so the page asks the
// stopped server nothing.
async function close(server: Own, page: Page) {
  await page.close();
  await server.stop();
}

const feedOf = (s: Own) => s.api<Feed>("GET", "/feed");
const escape = (x: string) => x.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
const lastAction = (page: Page) => page.getByRole("status", { name: "Last action" });
const waitingOn = (page: Page) => page.getByRole("list", { name: "Waiting on you" });
const has = async (s: Own, it: FeedItem) => (await feedOf(s)).items.some((x) => x.id === it.id);

async function findItem(s: Own, match: (it: FeedItem) => boolean, what: string): Promise<FeedItem> {
  let found: FeedItem | undefined;
  await expect
    .poll(
      async () => {
        found = (await feedOf(s)).items.find(match);
        return Boolean(found);
      },
      { message: what, timeout: 90_000 },
    )
    .toBe(true);
  return found as FeedItem;
}

async function openItem(page: Page, it: FeedItem): Promise<Locator> {
  const r = waitingOn(page)
    .getByRole("listitem")
    .filter({ has: page.getByText(it.title, { exact: true }) })
    .first();
  const button = r.getByRole("button", { name: new RegExp(`^${escape(it.title)}`) });
  if ((await button.getAttribute("aria-expanded")) !== "true") await button.click();
  const region = r.getByRole("region", { name: `Details: ${it.title}` });
  await expect(region).toBeVisible();
  return region;
}

// take answers an item with option id and the typed text, and waits out
// its undo window, so the server has taken it.
async function take(page: Page, s: Own, it: FeedItem, id: string, text = "") {
  const o = it.options.find((x) => x.id === id) as FeedOption;
  const region = await openItem(page, it);
  if (text) await region.getByRole("textbox", { name: /Your answer/ }).fill(text);
  await region.getByRole("button", { name: o.recommended ? `${o.label}, recommended` : o.label, exact: true }).click();
  await expect(lastAction(page)).toContainText(it.title);
  await sleep(((await feedOf(s)).undo_seconds + 2) * 1000);
}

// What GitHub says of the scenarios' pull requests (see harness/server.mjs):
// each open, green and approved in repo, merging when asked, its main green.
async function readyGitHub(prs: number[], repo?: string) {
  const h = await harness();
  const r = repo ?? h.githubRepo;
  const answers: Answers = {
    ...h.greenRepo(r),
    graphql: { data: { repository: { pullRequest: { reviewDecision: "APPROVED" } } } },
  };
  const merged: Answers = {};
  for (const n of prs) {
    Object.assign(answers, h.greenPull(n, r));
    merged[`repos/${r}/pulls/${n}`] = h.pull(n, true, r);
  }
  return { answers, merged };
}

interface Refusal {
  scenario: string;
  ticket: string;
  pr: number;
  // github is what GitHub says while the ticket is a Merge item; refused
  // what it says from the moment the person confirms the merge.
  github: { answers: Answers; merged: Answers };
  refused: (answers: Answers) => Answers;
  reason: RegExp;
}

// sameRead is how long afm's GitHub client answers a read again from its
// last answer without asking (internal/github's sameRead), with a margin.
const sameRead = 21_000;

// refusedMerge opens the ticket's Merge item and, while the person has it
// open, has GitHub change under it, and checks afm refuses the merge: the
// item is left, the bar names the reason, and GitHub was asked for no merge.
// It returns the server and page, still up.
//
// The page goes on showing what afm said as the person opened it, and nothing
// reads GitHub until afm's last reads are older than sameRead, so the merge
// is the first to read GitHub as it is now. Every answer is slow, so the
// feed the merge's request reads still holds the item afm last recorded.
async function refusedMerge(context: BrowserContext, afm: Afm, r: Refusal) {
  const { server, page } = await own(context, { github: r.github });
  try {
    await refuse(server, page, afm, r);
    return { server, page };
  } catch (err) {
    await close(server, page);
    throw err;
  }
}

async function refuse(server: Own, page: Page, afm: Afm, r: Refusal) {
  server.seed(afm.seeder, r.scenario);
  const it = await findItem(server, (x) => x.kind === "merge" && x.ticket === r.ticket, `${r.ticket}'s Merge item`);
  // The feed and Home are what read GitHub as the page polls them.
  const shown: Record<string, unknown> = { "/feed": await feedOf(server), "/home": await server.api("GET", "/home") };
  const feedURL = (url: URL) => url.pathname in shown;
  await page.route(feedURL, (route) => route.fulfill({ json: shown[new URL(route.request().url()).pathname] }));
  await go(page, "#/needs");
  const region = await openItem(page, it);
  await region.getByRole("button", { name: "Merge, recommended" }).click();
  const confirm = region.getByRole("alertdialog");
  await expect(confirm.getByRole("button", { name: "Confirm Merge" })).toBeVisible();
  // GitHub moves a pull request's updated_at as it changes, and afm reads
  // its checks and reviews again only once it has.
  const answers = r.refused(structuredClone(r.github.answers));
  const p = `repos/${(await harness()).githubRepo}/pulls/${r.pr}`;
  answers[p] = { ...(answers[p] as object), updated_at: new Date().toISOString() };
  const refused = { ...r.github, answers };
  server.setGitHub({ ...refused, delayMs: 600 });
  await sleep(sameRead);
  await confirm.getByRole("button", { name: "Confirm Merge" }).click();
  await expect(lastAction(page)).toContainText(`afm could not take it: Merge: ${it.title}`, { timeout: 90_000 });
  await expect(lastAction(page)).toContainText(r.reason);
  await expect(page.getByRole("region", { name: `Details: ${it.title}` })).toHaveCount(0);
  await page.unroute(feedURL);
  server.setGitHub(refused);
  const merges = server.calls().filter((c) => c.bin === "gh" && c.args.some((a) => a.endsWith(`/pulls/${r.pr}/merge`)));
  expect(merges, "the fake gh's log").toEqual([]);
  await expect.poll(async () => has(server, it), { timeout: 60_000 }).toBe(false);
}

test.describe("merges afm refuses", () => {
  test.describe.configure({ timeout: 240_000 });

  test("Merge on a pull request whose CI turned red is refused, saying which checks failed", async ({ context, afm, consoleErrors }) => {
    const github = await readyGitHub([2]);
    const { server, page } = await refusedMerge(context, afm, {
      scenario: "ready",
      ticket: "DEV-2",
      pr: 2,
      github,
      refused: (a) => ({
        ...a,
        "repos/acme/widgets/commits/h2/check-runs?per_page=100": {
          check_runs: [{ id: 2, name: "test", status: "completed", conclusion: "failure", app: { slug: "github-actions" }, check_suite: { id: 2 } }],
        },
      }),
      reason: /checks failed: test/,
    });
    await close(server, page);
    allowRefusals(consoleErrors);
  });

  test("Merge on a pull request no one has approved is refused, saying so", async ({ context, afm, consoleErrors }) => {
    const github = await readyGitHub([2]);
    const { server, page } = await refusedMerge(context, afm, {
      scenario: "ready",
      ticket: "DEV-2",
      pr: 2,
      github,
      refused: (a) => ({
        ...a,
        graphql: { data: { repository: { pullRequest: { reviewDecision: "REVIEW_REQUIRED" } } } },
        "repos/acme/widgets/pulls/2/reviews?per_page=100": [],
      }),
      reason: /not approved/,
    });
    await close(server, page);
    allowRefusals(consoleErrors);
  });

  test("Merge on a pull request whose blocker has not merged is refused, naming the blocker", async ({ context, afm, consoleErrors }) => {
    // DEV-1 merges after DEV-2, whose #2 reads merged until the person
    // confirms, then open again.
    const github = await readyGitHub([1, 2]);
    const h = await harness();
    github.answers["repos/acme/widgets/pulls/2"] = h.pull(2, true);
    const { server, page } = await refusedMerge(context, afm, {
      scenario: "blocked",
      ticket: "DEV-1",
      pr: 1,
      github,
      refused: (a) => ({ ...a, "repos/acme/widgets/pulls/2": h.pull(2, false) }),
      reason: /DEV-2 blocks it and has not merged/,
    });
    await close(server, page);
    allowRefusals(consoleErrors);
  });

  test("a red base holds its pull request in Merging on their own, waiting on the base, and Merge is refused naming it", async ({
    context,
    afm,
    consoleErrors,
  }) => {
    // main moves on to b2, whose CI failed, and DEV-2's head lacks it.
    const github = await readyGitHub([2]);
    const { server, page } = await refusedMerge(context, afm, {
      scenario: "ready",
      ticket: "DEV-2",
      pr: 2,
      github,
      refused: (a) => ({
        ...a,
        "repos/acme/widgets/branches/main": { name: "main", commit: { sha: "b2" } },
        "repos/acme/widgets/commits/b2/check-runs?per_page=100": {
          check_runs: [{ id: 9, name: "test", status: "completed", conclusion: "failure", app: { slug: "github-actions" }, check_suite: { id: 9 } }],
        },
        "repos/acme/widgets/commits/b2/status?per_page=100": { state: "failure", statuses: [] },
        "repos/acme/widgets/compare/b2...h2?per_page=1": { status: "diverged", ahead_by: 1, behind_by: 1 },
      }),
      reason: /main is red/,
    });
    await expect
      .poll(async () => (await feedOf(server)).merging.find((m) => m.ticket === "DEV-2")?.why ?? "", { timeout: 60_000 })
      .toMatch(/^main is red/);
    await go(page, "#/needs");
    const merging = page.getByRole("region", { name: "Merging on their own" });
    await expect(merging.getByRole("listitem").filter({ hasText: "DEV-2" })).toContainText("main is red", { timeout: 30_000 });
    await close(server, page);
    allowRefusals(consoleErrors);
  });
});

test("a builder's question answered with Reply while its builder works leaves the feed, and its timeline says it was answered", async ({
  context,
  afm,
}) => {
  test.setTimeout(180_000);
  const { server, page } = await own(context);
  try {
    server.seed(afm.seeder, "question");
    const it = await findItem(server, (x) => x.kind === "question" && x.ticket === "DEV-1", "DEV-1's builder's question");
    await go(page, "#/needs");
    await take(page, server, it, "reply", "e2e: yes, by name");
    await expect(lastAction(page)).toContainText("Done: Reply");
    expect(await has(server, it)).toBe(false);
    await go(page, `#/work?ticket=DEV-1&run=${it.run}`);
    const timeline = page.getByRole("dialog", { name: "Ticket DEV-1" }).getByRole("list", { name: "Timeline" });
    await expect(timeline).toContainText(/Question \d+ answered/, { timeout: 30_000 });
    await expect(timeline).toContainText("e2e: yes, by name");
  } finally {
    await close(server, page);
  }
});

interface Ticket {
  state: string;
  waits?: string;
}

test("a decision answered to wait for another ticket's merge holds its ticket, and merging that ticket moves it on with no other step", async ({
  context,
  afm,
}) => {
  test.setTimeout(360_000);
  // DEV-2 is alone in acme/gizmos, so nothing else is in its merge line.
  const { server, page } = await own(context, { github: await readyGitHub([2], "acme/gizmos") });
  try {
    // A run whose architect holds DEV-4 for a person's decision, as the
    // shared servers are seeded.
    const run = await server.plan(["DEV-3", "DEV-4"], { allowDevBuild: true });
    await server.api("POST", `/runs/${run.id}/plan/approve`, { by: "e2e" });
    const decision = await findItem(server, (x) => x.kind === "decision" && x.ticket === "DEV-4", "the decision holding DEV-4");
    server.seed(afm.seeder, "ready", "acme/gizmos");
    await go(page, "#/needs");
    await take(page, server, decision, decision.options[0]?.id ?? "1", "e2e: resume DEV-4 only after DEV-2 merges");
    const dev4 = () => server.api<Ticket>("GET", `/tickets/DEV-4?run=${run.id}`);
    await expect
      .poll(async () => JSON.stringify(await dev4()), { timeout: 120_000, message: "DEV-4 held until DEV-2 merges" })
      .toMatch(/"state":"held".*waits for DEV-2 to merge|waits for DEV-2 to merge.*"state":"held"/);

    const merge = await findItem(server, (x) => x.kind === "merge" && x.ticket === "DEV-2", "DEV-2's Merge item");
    const region = await openItem(page, merge);
    await region.getByRole("button", { name: "Merge, recommended" }).click();
    await region.getByRole("alertdialog").getByRole("button", { name: "Confirm Merge" }).click();
    await expect(lastAction(page)).toContainText("merged DEV-2's pull request #2", { timeout: 60_000 });
    await expect.poll(async () => (await dev4()).state, { timeout: 60_000, message: "DEV-4 moved on once DEV-2 merged" }).not.toBe("held");
  } finally {
    await close(server, page);
  }
});

test("with plenty of disk space no disk item is in the feed; with little the item says what is free against the limit", async ({ context, afm }) => {
  test.setTimeout(180_000);
  const { server, page } = await own(context);
  try {
    server.seed(afm.seeder, "disk-healthy");
    // The run's own read of the store is what the feed shows: read it a few
    // times, as an item would show on the first.
    for (let i = 0; i < 3; i++) {
      expect((await feedOf(server)).items.filter((x) => x.kind === "disk")).toEqual([]);
      await sleep(500);
    }
    await go(page, "#/needs");
    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    await expect(waitingOn(page).getByRole("button", { name: /^Disk/ })).toHaveCount(0);

    server.seed(afm.seeder, "disk-low");
    const it = await findItem(server, (x) => x.kind === "disk", "the low disk item");
    expect(it.title).toMatch(/3\.0 GB free on the host, under the \d+ GB limit/);
    expect(it.title).toMatch(/2\.0 GB free in Docker, under the \d+ GB limit/);
    await go(page, "#/needs");
    // The item's title is what is free against the limit, on its row.
    await expect(waitingOn(page).getByRole("button", { name: new RegExp(`^${escape(it.title)}`) })).toBeVisible();
  } finally {
    await close(server, page);
  }
});

test("an MCP server that goes down raises a connection item naming it and what to do, and coming back clears it", async ({ context }) => {
  test.setTimeout(180_000);
  const { server, page } = await own(context, { builderTools: ["mcp__widgetdb__query"] });
  const down = join(server.home, "mcp-down-widgetdb");
  const item = async () => (await feedOf(server)).items.find((x) => x.id === "connection:mcp:widgetdb");
  try {
    await server.api("GET", "/connections?fresh=1");
    expect(await item(), "widgetdb connects at first").toBeUndefined();
    writeFileSync(down, "");
    await server.api("GET", "/connections?fresh=1");
    await expect.poll(async () => Boolean(await item()), { timeout: 30_000 }).toBe(true);
    const it = (await item()) as FeedItem;
    expect(it.title).toBe("MCP server widgetdb does not answer");
    await go(page, "#/needs");
    const region = await openItem(page, it);
    await expect(region).toContainText("Failed to connect");
    await expect(region).toContainText("Turn your VPN on if widgetdb needs it, and start the server");

    rmSync(down, { force: true });
    await server.api("GET", "/connections?fresh=1");
    await expect.poll(async () => Boolean(await item()), { timeout: 30_000 }).toBe(false);
    // The page is on Needs you already, so it shows the change at its next
    // read of the feed, at most 15 seconds on (useFeed's feedPoll).
    await go(page, "#/needs");
    await expect(page.getByRole("button", { name: /^MCP server widgetdb does not answer/ })).toHaveCount(0, { timeout: 30_000 });
  } finally {
    if (existsSync(down)) rmSync(down, { force: true });
    await close(server, page);
  }
});

test("Continue on a stopped run starts it again, and it is no longer stopped", async ({ context }) => {
  test.setTimeout(240_000);
  const { server, page } = await own(context);
  const state = async (id: number) => (await server.api<{ run: { state: string } }>("GET", `/runs/${id}`)).run.state;
  try {
    const run = await server.plan(["DEV-1"], { allowDevBuild: true });
    await server.api("POST", `/runs/${run.id}/plan/approve`, { by: "e2e" });
    await expect.poll(async () => state(run.id), { timeout: 60_000 }).toBe("running");
    await server.api("POST", `/runs/${run.id}/stop`);
    await expect.poll(async () => state(run.id), { timeout: 60_000 }).toBe("stopped");

    await go(page, `#/work?run=${run.id}`);
    const card = page.getByRole("region", { name: `Run ${run.id}` });
    await card.getByRole("button", { name: "Continue" }).click();
    await expect.poll(async () => state(run.id), { timeout: 60_000, message: "the run left stopped" }).not.toBe("stopped");
    await expect(card.getByRole("button", { name: "Continue" })).toHaveCount(0, { timeout: 30_000 });
  } finally {
    await close(server, page);
  }
});

test("Setup saves a project's new base branch, and refuses one the repo does not have next to the field", async ({ context, consoleErrors }) => {
  test.setTimeout(120_000);
  // release is pushed to the clone's remote, so it is a branch afm finds.
  const { server, page } = await own(context, { branches: ["release"] });
  try {
    await go(page, "#/setup?section=repos&project=widgets");
    await page.getByLabel("Your name").fill("e2e");
    const form = page.getByRole("form", { name: "Project" });
    const base = form.getByLabel("Base branch");
    await expect(base).toHaveValue("main");
    await base.fill("release");
    await form.getByRole("button", { name: "Save project" }).click();
    await expect(form.getByRole("status")).toContainText("Saved");
    const kept = await server.api<{ options: { Base: string } }>("GET", "/projects/widgets");
    expect(kept.options.Base).toBe("release");

    await base.fill("no-such-branch");
    await form.getByRole("button", { name: "Save project" }).click();
    await expect(base).toHaveAttribute("aria-invalid", "true");
    await expect(base).toHaveAccessibleDescription(/no-such-branch/);
    expect((await server.api<{ options: { Base: string } }>("GET", "/projects/widgets")).options.Base).toBe("release");
    allowRefusals(consoleErrors);
  } finally {
    await close(server, page);
  }
});
