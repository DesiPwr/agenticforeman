import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { Page } from "@playwright/test";
import { expect, go, test } from "./fixtures";

// Workers report their resources: a conductor of its own, seeded
// with an approved online worker (internal/e2eseed's worker scenario), and
// a real worker afm process beside it. Its machine's figures reach the
// conductor every second from the test-only seeder's -report, with the
// machine's own key, and can be set from a file each report reads, so a
// flow can make it low on disk and recover it.

interface Conductor {
  url: string;
  home: string;
  tokenFile: string;
  api<T = unknown>(method: string, path: string, body?: unknown): Promise<T>;
  signInURL(): Promise<string>;
  seed(seeder: string, scenario: string, repo?: string): void;
  stop(): Promise<void>;
}

interface Worker {
  stop(): Promise<void>;
}

interface Harness {
  start(): Promise<Conductor>;
  startWorker(conductor: Conductor): Promise<Worker>;
  startReporter(seeder: string, conductor: Conductor, o: { machine: string; figures: string; every?: string }): Promise<Worker>;
}

interface Feed {
  items: { id: string; title: string }[];
}

const harness = async () => (await import("./harness/server.mjs")) as unknown as Harness;

// The worker the scenario approves, and the ticket it places.
const machine = "e2e-worker";

test("a worker's figures update without reload, its panel charts them, low disk raises and clears an item, and Work says where a ticket builds", async ({
  afm,
  context,
}) => {
  test.setTimeout(120_000);
  const h = await harness();
  const conductor = await h.start();
  const dir = mkdtempSync(join(tmpdir(), "afm-e2e-figures-"));
  const figures = join(dir, "figures.json");
  const set = (f: Record<string, number>) => writeFileSync(figures, JSON.stringify(f));
  let worker: Worker | undefined;
  let reporter: Worker | undefined;
  let page: Page | undefined;
  try {
    conductor.seed(afm.seeder, "worker");
    set({ memory_free_mb: 3072, disk_free_mb: 200_000 });
    // The worker process runs beside the conductor, and its machine's
    // figures reach the conductor from the test-only reporter, with the
    // machine's own key: afm serve has no test-only way in.
    worker = await h.startWorker(conductor);
    reporter = await h.startReporter(afm.seeder, conductor, { machine, figures });
    page = await context.newPage();
    await page.goto(await conductor.signInURL());
    await go(page, "#/setup?section=remote");

    // The row shows the worker's current figures and what it affords.
    const row = page.getByRole("listitem", { name: `Machine ${machine}` });
    await expect(row).toContainText("3.0 GB free", { timeout: 20_000 });
    await expect(row).toContainText(/approved 2, can afford \d+ now/);
    // They update without a reload.
    set({ memory_free_mb: 5120, disk_free_mb: 200_000 });
    await expect(row).toContainText("5.0 GB free", { timeout: 20_000 });

    // Its panel shows the charts and the shares.
    await row.getByRole("button", { name: `Show ${machine}'s figures` }).click();
    const panel = page.getByRole("region", { name: `${machine}'s figures` });
    for (const chart of ["Free memory", "Load average", "Free disk", "Docker memory used", "Plan usage"]) {
      await expect(panel.getByRole("img", { name: new RegExp(`^${chart} over the last 24 hours`) })).toBeVisible();
    }
    await expect(panel.getByRole("table", { name: "Shares" })).toContainText("the owner's own work");

    // Low disk raises one Needs you item naming the machine, the figure
    // and its limit, and it clears itself on recovery.
    set({ memory_free_mb: 5120, disk_free_mb: 1000 });
    // One item per figure, however many workers are low on it.
    const alertId = "machine_alert:disk";
    await expect.poll(async () => (await conductor.api<Feed>("GET", "/feed")).items.filter((i) => i.id === alertId).length, { timeout: 20_000 }).toBe(1);
    const item = (await conductor.api<Feed>("GET", "/feed")).items.find((i) => i.id === alertId);
    expect(item?.title).toContain(machine);
    expect(item?.title).toContain("free disk");
    expect(item?.title).toContain("limit");
    await expect(row).toContainText("under its limit");
    await go(page, "#/needs");
    await expect(page.getByText(/e2e-worker: free disk is .* under its limit/).first()).toBeVisible({ timeout: 20_000 });
    set({ memory_free_mb: 5120, disk_free_mb: 200_000 });
    await expect.poll(async () => (await conductor.api<Feed>("GET", "/feed")).items.some((i) => i.id === alertId), { timeout: 20_000 }).toBe(false);

    // A ticket's reason for its machine shows in Work.
    await go(page, "#/work");
    await expect(page.getByText(/Builds on conductor: conductor builds it: its repo is already cloned/)).toBeVisible({ timeout: 20_000 });
  } finally {
    await page?.close();
    await reporter?.stop();
    await worker?.stop();
    await conductor.stop();
    rmSync(dir, { recursive: true, force: true });
  }
});
