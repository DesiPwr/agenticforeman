import { expect, go, test } from "./fixtures";

// The old pages' flows, moved to the new homes of what they did:
// a new run from + Start work, a run's tickets on Work, and a decision
// answered on Needs you.

interface RunSummary {
  run: { id: number; state: string };
}

interface Decision {
  id: number;
  applied_at?: string;
  not_applied?: string;
  applied?: unknown[];
}

interface FeedItem {
  server: string;
  kind: string;
  title: string;
  decision?: number;
  options: { id: string; label: string; recommended?: boolean }[];
}

// The architect's turns are the fake claude's, so a plan takes seconds;
// the bound is for a slow machine, not for a real architect.
const planning = 60_000;

test("+ Start work > Pick tickets from a project plans the tickets, and the run appears in Work's run filter", async ({ page, afm }) => {
  const before = new Set((await afm.api<RunSummary[]>("GET", "/runs")).map((s) => s.run.id));
  await go(page, "#/needs");
  await page.getByRole("button", { name: "Pick tickets from a project" }).click();
  const form = page.getByRole("form", { name: "New run" });
  await expect(form.getByLabel("Project", { exact: true })).toHaveValue("widgets");
  await form.getByLabel("Or paste ticket keys", { exact: true }).fill("DEV-1, DEV-2");
  await form.getByRole("button", { name: "Plan 2 tickets" }).click();
  // A refusal, such as the architect's runner finding no time cap,
  // shows as the form's alert instead.
  await expect(form.getByRole("alert")).toHaveCount(0);
  await expect(form.getByRole("status")).toContainText("Planned DEV-1, DEV-2", { timeout: planning });
  await expect(form.getByRole("alert")).toHaveCount(0);

  const made = (await afm.api<RunSummary[]>("GET", "/runs")).find((s) => !before.has(s.run.id));
  expect(made, "the plan made a run").toBeDefined();
  await go(page, "#/work");
  const runs = page.getByRole("combobox", { name: "Run", exact: true });
  const label = `this server · run ${made?.run.id} ·`;
  await expect
    .poll(async () => (await runs.locator("option").allTextContents()).some((t) => t.startsWith(label)), {
      message: `Work's run filter offers ${label}`,
      timeout: planning,
    })
    .toBe(true);
});

test("a run picked on Work lists its tickets once loaded, and never says No tickets yet for a run that has them", async ({ page, afm }) => {
  // Watches every change to the page from before the run opens, so a
  // "No tickets yet" shown only while its report loads is still caught.
  await page.evaluate(() => {
    const w = window as unknown as { sawNoTickets: boolean };
    w.sawNoTickets = false;
    const look = () => {
      if (document.body.innerText.includes("No tickets yet")) w.sawNoTickets = true;
    };
    new MutationObserver(look).observe(document.body, { childList: true, subtree: true, characterData: true });
    look();
  });
  await go(page, `#/work?run=${afm.running}`);
  const tickets = page.getByRole("region", { name: "Tickets" });
  await expect(tickets.getByText("DEV-3", { exact: true }).first()).toBeVisible({ timeout: planning });
  const saw = await page.evaluate(() => (window as unknown as { sawNoTickets: boolean }).sawNoTickets);
  expect(saw, `run ${afm.running} said "No tickets yet" while it loaded`).toBe(false);
});

test("answering DEV-4's decision on Needs you changes what the run does, or says why it cannot", async ({ page, afm }) => {
  let it: FeedItem | undefined;
  await expect
    .poll(
      async () => {
        it = (await afm.api<{ items: FeedItem[] }>("GET", "/feed")).items.find((x) => x.server === "" && x.decision === afm.decision);
        return Boolean(it);
      },
      { message: `decision ${afm.decision} on Needs you`, timeout: planning },
    )
    .toBe(true);
  if (!it) return;
  // Option 2 builds DEV-4 without the repo it names.
  const o = it.options.find((x) => x.id === "2") ?? it.options[1];
  if (!o) throw new Error(`decision ${afm.decision} has no second option`);
  await go(page, "#/needs");
  const row = page.getByRole("list", { name: "Waiting on you" }).getByRole("listitem").filter({ hasText: it.title }).filter({ hasText: "This server" }).first();
  const toggle = row.locator("button[aria-expanded]").first();
  if ((await toggle.getAttribute("aria-expanded")) !== "true") await toggle.click();
  const details = row.getByRole("region", { name: `Details: ${it.title}` });
  await details.getByRole("button", { name: o.recommended ? `${o.label}, recommended` : o.label, exact: true }).click();
  await expect(page.getByRole("status", { name: "Last action" })).toContainText(it.title);
  // And afm then acts on it: applies it, or records why it cannot.
  await expect
    .poll(
      async () => {
        const d = await afm.api<Decision>("GET", `/decisions/${afm.decision}`);
        return Boolean(d.applied_at || d.not_applied || (d.applied && d.applied.length > 0));
      },
      { message: `decision ${afm.decision} was neither applied nor said to be not applied`, timeout: planning },
    )
    .toBe(true);
});
