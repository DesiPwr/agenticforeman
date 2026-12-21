import { execFileSync } from "node:child_process";
import process from "node:process";
import { setTimeout as sleep } from "node:timers/promises";
import { expect, test, type Afm } from "./fixtures";

// The operator feed across the main server and "team", a second
// real afm serve it names in its servers.toml, with "gone" named but down.

interface FeedItem {
  id: string;
  server: string;
  kind: string;
  title: string;
  run?: number;
  options: { id: string; undo: boolean }[];
}

interface Feed {
  items: FeedItem[];
  undo_seconds: number;
}

interface FeedAction {
  id: string;
  server: string;
  state: string;
}

// line is an item as afm inbox prints its first line.
const line = (it: FeedItem) => `${it.server ? `[${it.server}] ` : ""}${it.kind}  ${it.title}`;

// inboxLines are the items afm inbox prints, in its order: each item's
// first line, before what is merging and each server's switches.
function inboxLines(afm: Afm): string[] {
  const out = execFileSync(afm.bin, ["inbox"], {
    env: { ...process.env, HOME: afm.home, AFM_API_ADDR: afm.addr, AFM_API_TOKEN_FILE: afm.tokenFile },
    encoding: "utf8",
  });
  const lines: string[] = [];
  for (const l of out.split("\n")) {
    if (l === "Merging" || l === "afm resolves itself" || l === "Switches") break;
    if (l === "" || l.startsWith(" ") || l === "Nothing needs you.") continue;
    lines.push(l);
  }
  return lines;
}

async function teamAPI<T>(afm: Afm, method: string, path: string): Promise<T> {
  const res = await fetch(afm.team.url + path, { method, headers: { Authorization: `Bearer ${afm.team.token}` } });
  if (!res.ok) throw new Error(`team ${method} ${path}: ${res.status} ${await res.text()}`);
  return (await res.json()) as T;
}

// refused is a call's status when the server refuses it.
async function refused(afm: Afm, path: string, body: unknown): Promise<number> {
  const res = await fetch(afm.url + path, {
    method: "POST",
    headers: { Authorization: `Bearer ${afm.token}`, "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  return res.status;
}

// everyKind is each kind of item the two servers' fixture raises between
// them (global-setup.mjs and internal/e2eseed).
const everyKind = [
  "answer_not_applied",
  "base_red",
  "connection",
  "decision",
  "disk",
  "document",
  "github_limit",
  "held",
  "low_disk",
  "merge",
  "message",
  "plan",
  "question",
  "review",
  "setup",
  "stalled",
  "tracker",
  "unplaced",
  "usage_limit",
];

const kinds = (f: Feed) => [...new Set(f.items.map((it) => it.kind))].sort();

test("the feed, afm inbox and the menu count show the same items of every kind from both servers, in the same order", async ({ page, afm }) => {
  // Some kinds come from reads the servers make in the background (GitHub,
  // plan usage, setup checks), so the feed is read until all are in.
  await expect
    .poll(async () => {
      const got = kinds(await afm.api<Feed>("GET", "/feed"));
      return everyKind.filter((k) => !got.includes(k));
    }, {
      message: "every kind of item in the feed",
      timeout: 60_000,
    })
    .toEqual([]);
  const first = await afm.api<Feed>("GET", "/feed");
  const servers = new Set(first.items.map((it) => it.server));
  expect(servers.has(""), "the main server's own items").toBe(true);
  expect(servers.has("team"), "team's items").toBe(true);
  expect(first.items.map((it) => it.id)).toContain("connection:gone");
  // Runs move on while the test reads, so the two reads are taken again
  // until they agree on one state of the servers.
  await expect
    .poll(
      async () => {
        const before = (await afm.api<Feed>("GET", "/feed")).items.map(line);
        const printed = inboxLines(afm);
        const after = (await afm.api<Feed>("GET", "/feed")).items.map(line);
        return JSON.stringify(before) === JSON.stringify(after) ? JSON.stringify(printed) === JSON.stringify(before) : "moving";
      },
      { message: "afm inbox printed the feed's items in the feed's order", timeout: 60_000 },
    )
    .toBe(true);
  for (let tries = 0; ; tries++) {
    const n = (await afm.api<Feed>("GET", "/feed")).items.length;
    await page.reload();
    // The top bar's link is to Needs you, named for it.
    const menu = page.getByRole("link", { name: /^Waiting on you, / }).first();
    await expect(menu).toBeVisible();
    const label = await menu.getAttribute("aria-label");
    const again = (await afm.api<Feed>("GET", "/feed")).items.length;
    if (n === again) {
      expect(label).toBe(n === 0 ? "Waiting on you, no items" : `Waiting on you, ${n} item${n === 1 ? "" : "s"}`);
      break;
    }
    if (tries > 10) throw new Error("the feed kept changing while the menu was read");
  }
});

test("undo inside the window puts the item back, and nothing is done", async ({ afm }) => {
  const feed = await afm.api<Feed>("GET", "/feed");
  const plan = feed.items.find((it) => it.server === "" && it.kind === "plan" && it.run === afm.waiting);
  expect(plan, `run ${afm.waiting}'s plan in the feed`).toBeDefined();
  const a = await afm.api<FeedAction>("POST", "/feed/act", { server: "", item: plan?.id, option: "dismiss", text: "e2e: undone at once", by: "e2e" });
  expect(a.state).toBe("pending");
  // Both servers have a plan:<run>, so an item is its server and id.
  const ids = async () => (await afm.api<Feed>("GET", "/feed")).items.map((it) => `${it.server}/${it.id}`);
  expect(await ids()).not.toContain(`/${plan?.id}`);
  const u = await afm.api<FeedAction>("POST", "/feed/undo", { server: "", action: a.id });
  expect(u.state).toBe("undone");
  expect(await ids()).toContain(`/${plan?.id}`);
  // And once the window would have passed, the plan still waits.
  await sleep((feed.undo_seconds + 1) * 1000);
  const view = await afm.api<{ state: string }>("GET", `/runs/${afm.waiting}/plan`);
  expect(view.state).toBe("waiting");
});

test("approving team's plan through the main server's feed starts its run, and undo after the window is refused", async ({ afm }) => {
  const feed = await afm.api<Feed>("GET", "/feed");
  const plan = feed.items.find((it) => it.server === "team" && it.kind === "plan" && it.run === afm.team.approve);
  expect(plan, `team's run ${afm.team.approve} plan in the feed`).toBeDefined();
  const approve = plan?.options.find((o) => o.id === "approve");
  expect(approve?.undo, "approving says it can be undone").toBe(true);
  const a = await afm.api<FeedAction>("POST", "/feed/act", { server: "team", item: plan?.id, option: "approve", by: "e2e" });
  expect(a).toMatchObject({ server: "team", state: "pending" });
  await sleep((feed.undo_seconds + 1) * 1000);
  expect(await refused(afm, "/feed/undo", { server: "team", action: a.id })).toBe(409);
  // The team server took it as afm approve does: the plan is approved and
  // its run leaves planned.
  await expect
    .poll(async () => (await teamAPI<{ state: string }>(afm, "GET", `/runs/${afm.team.approve}/plan`)).state, { timeout: 60_000 })
    .toBe("approved");
  await expect
    .poll(async () => (await teamAPI<{ run: { state: string } }>(afm, "GET", `/runs/${afm.team.approve}`)).run.state, { timeout: 60_000 })
    .not.toBe("planned");
  expect((await afm.api<Feed>("GET", "/feed")).items.map((it) => `${it.server}/${it.id}`)).not.toContain(`team/${plan?.id}`);
});
