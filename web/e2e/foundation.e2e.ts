import { readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test } from "./fixtures";

// The foundation flow: three tickets that each design the same
// machine record chain three in a row, so the architect proposes a
// foundation ticket. The operator sees both shapes on the plan and approves
// it with the split from the UI; afm files the foundation in the tracker,
// adds the builds-on line to each other ticket and plans it first. The flow
// starts a throwaway server of its own, whose tracker alone holds the three.

interface PlanView {
  state: string;
  tickets: { key: string }[];
  foundation?: { key?: string; decision?: string; planned_text: string; with_split_text: string };
}

interface Own {
  dir: string;
  api<T = unknown>(method: string, path: string, body?: unknown): Promise<T>;
  signInURL(): Promise<string>;
  plan(keys: string[]): Promise<{ id: number }>;
  stop(): Promise<void>;
}

interface Harness {
  start(o?: { foundation?: boolean }): Promise<Own>;
}

// The harness is an ES module, which Playwright's compiled tests load only
// by import().
const harness = async () => (await import("./harness/server.mjs")) as unknown as Harness;

const keys = ["DEV-121", "DEV-122", "DEV-123"];

test("a plan chained on shared new design is approved with its proposed foundation from the plan page", async ({ context }) => {
  test.setTimeout(180_000);
  const server = await (await harness()).start({ foundation: true });
  const page = await context.newPage();
  try {
    const run = await server.plan(keys);
    const planned = await server.api<PlanView>("GET", `/runs/${run.id}/plan`);
    expect(planned.foundation, "the plan proposes a foundation").toBeDefined();

    await page.goto(await server.signInURL());
    await page.goto(`${new URL(page.url()).origin}/#/needs?plan=${run.id}`);
    const panel = page.getByRole("dialog", { name: `Run ${run.id}'s plan` });
    const card = panel.getByLabel("Proposed foundation");
    await expect(card).toContainText("Worker machines: the machine record as a fixed contract");
    await expect(card).toContainText("3 in a row, 1 builder at a time");
    await expect(card).toContainText("foundation first, then 3 at once");

    await panel.getByRole("button", { name: "Approve with the foundation" }).click();
    await expect(panel.getByRole("status")).toContainText("Approved with the foundation DEV-124 split out");

    const approved = await server.api<PlanView>("GET", `/runs/${run.id}/plan`);
    expect(approved.state).toBe("approved");
    expect(approved.foundation?.decision).toBe("accepted");
    expect(approved.tickets[0]?.key).toBe("DEV-124");
    const tickets = join(server.dir, "pack", "tickets");
    expect(readFileSync(join(tickets, "DEV-124.md"), "utf8")).toContain("type Machine and its stored record exist, with tests");
    for (const k of keys) {
      expect(readFileSync(join(tickets, `${k}.md`), "utf8")).toContain("Builds on DEV-124, which lands the machine record, and only adds to it.");
    }
  } finally {
    await page.close();
    await server.stop();
  }
});
