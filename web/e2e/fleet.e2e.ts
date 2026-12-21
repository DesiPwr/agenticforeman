import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, go, test } from "./fixtures";

// Many workers, not two: a conductor of the flow's own with five
// worker machines beside it, each joined by its own link, approved, and
// connected with afm worker connect. Each one's figures reach the
// conductor from the test-only seeder's -report, held calm, so placement
// weighs the five alike whatever load the machine running the suite has.
// A run's tickets are placed across them; one worker is killed and its
// work taken back; another is removed from Setup's list; and the
// conductor shows all of it.

interface Worker {
  logText(): string;
  kill(): Promise<void>;
  stop(): Promise<void>;
}

interface Joiner {
  stop(): Promise<void>;
}

interface Started {
  name: string;
  joiner: Joiner;
  worker: Worker;
}

interface Conductor {
  dir: string;
  url: string;
  home: string;
  api<T = unknown>(method: string, path: string, body?: unknown): Promise<T>;
  signInURL(): Promise<string>;
  logTail(lines?: number): string;
  plan(keys: string[], o?: { allowDevBuild?: boolean; builders?: number }): Promise<{ id: number }>;
  stop(): Promise<void>;
}

interface Harness {
  start(o?: { workers?: boolean; workerTimeout?: string }): Promise<Conductor>;
  startWorkers(conductor: Conductor, n: number, o?: { prefix?: string; checkInEvery?: string; every?: string }): Promise<Started[]>;
  startReporter(seeder: string, conductor: Conductor, o: { machine: string; figures: string; every?: string }): Promise<{ stop(): Promise<void> }>;
}

interface Presence {
  machine: string;
  state: string;
  why: string;
  work: { ticket: string; run: number; to: string }[];
}

interface Work {
  tickets: { run: number; key: string; machine?: string; placed_why?: string }[];
}

interface Feed {
  items: { id: string; kind: string; title: string; details: string }[];
}

const harness = async () => (await import("./harness/server.mjs")) as unknown as Harness;

// diagnose says where run's tickets stand and why each worker does or
// does not get work, for a flow that times out waiting on placement.
async function diagnose(server: Conductor, run: number): Promise<string> {
  const read = async (path: string) => {
    try {
      return await server.api<unknown>("GET", path);
    } catch (err) {
      return String(err);
    }
  };
  const work = (await read("/work")) as { tickets?: unknown[] };
  const tickets = (work.tickets ?? []).filter((t) => (t as { run?: number }).run === run);
  return [
    `run ${run}'s tickets: ${JSON.stringify(tickets, null, 1)}`,
    `board: ${JSON.stringify(await read("/workers/board"), null, 1)}`,
    `resources: ${JSON.stringify(await read("/workers/resources"))}`,
    `the conductor's log of placing, queueing and holding:\n${server
      .logTail(4000)
      .split("\n")
      .filter((l) => /placed|queued|held|capacity|builder|stalled/i.test(l))
      .slice(-80)
      .join("\n")}`,
  ].join("\n");
}

const count = 5;

// calm are figures no check holds a worker for: room everywhere, idle,
// on mains, little plan usage, two slots afforded.
const calm = {
  cpus: 8,
  load: 0.5,
  cpu_idle: 90,
  memory_total_mb: 32_768,
  memory_free_mb: 16_384,
  docker_limit_mb: 16_384,
  docker_used_mb: 1024,
  owner_cpu_percent: 5,
  round_trip_ms: 5,
  disk_free_mb: 200_000,
  docker_disk_free_mb: 100_000,
  usage: 0.1,
  weekly_usage: 0.1,
  affordable: 2,
  power: "mains",
  battery_percent: -1,
};

test("five workers join and are approved, a run's tickets are placed across them, one lost has its work taken back, another is removed, and the conductor shows it all", async ({
  afm,
  context,
}) => {
  test.setTimeout(600_000);
  const h = await harness();
  const server = await h.start({ workers: true, workerTimeout: "4s" });
  const stops: (() => Promise<void>)[] = [() => server.stop()];
  const dir = mkdtempSync(join(tmpdir(), "afm-e2e-fleet-"));
  stops.push(async () => rmSync(dir, { recursive: true, force: true }));
  try {
    // Five machines join, each by its own link, and are approved.
    const workers = await h.startWorkers(server, count, { every: "1h" });
    for (const w of workers) {
      stops.unshift(() => w.joiner.stop());
      stops.unshift(() => w.worker.stop());
      const figures = join(dir, `${w.name}.json`);
      writeFileSync(figures, JSON.stringify(calm));
      const reporter = await h.startReporter(afm.seeder, server, { machine: w.name, figures, every: "1s" });
      stops.unshift(() => reporter.stop());
    }
    const names = workers.map((w) => w.name);
    const presence = () => server.api<Presence[]>("GET", "/workers/presence");
    await expect
      .poll(async () => (await presence()).filter((p) => names.includes(p.machine) && p.state === "online").length, {
        message: "all five check in",
        timeout: 60_000,
      })
      .toBe(count);

    // Setup lists all five, counted by state.
    const page = await context.newPage();
    stops.unshift(() => page.close());
    await page.goto(await server.signInURL());
    await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible();
    await go(page, "#/setup?section=remote");
    const remote = page.getByRole("region", { name: "Remote resources" });
    await expect(remote.getByRole("status", { name: "Machines by state" })).toHaveText(`${count} online`, { timeout: 30_000 });
    for (const n of names) await expect(remote.getByRole("listitem", { name: `Machine ${n}` })).toBeVisible();

    // A run's tickets are placed across the workers, each reason naming
    // the runner-up.
    const run = await server.plan(["DEV-1", "DEV-2", "DEV-3", "DEV-5"], { allowDevBuild: true, builders: 6 });
    await server.api("POST", `/runs/${run.id}/plan/approve`, { by: "e2e" });
    stops.unshift(async () => {
      await server.api("POST", `/runs/${run.id}/stop`).catch(() => undefined);
    });
    const placed = async () =>
      (await server.api<Work>("GET", "/work")).tickets.filter((t) => t.run === run.id && t.machine && names.includes(t.machine));
    try {
      await expect
        .poll(async () => new Set((await placed()).map((t) => t.machine)).size, { message: "tickets spread over the workers", timeout: 180_000 })
        .toBeGreaterThanOrEqual(2);
    } catch (err) {
      throw new Error(`${String(err)}\n${await diagnose(server, run.id)}`, { cause: err });
    }
    for (const t of await placed()) expect(t.placed_why).toContain("the runner-up was");
    const onWorkers = await placed();
    await go(page, "#/work");
    await expect(page.getByText(new RegExp(`Builds on ${onWorkers[0]?.machine ?? "box"}`)).first()).toBeVisible({ timeout: 30_000 });

    // One worker is lost: killed, it says nothing more, and past the
    // timeout the conductor marks it offline, takes its ticket back and
    // says so in one Needs you item.
    const lost = onWorkers[0]?.machine ?? "";
    const lostTicket = onWorkers[0]?.key ?? "";
    const lostWorker = workers.find((w) => w.name === lost);
    expect(lostWorker, `the worker ${lost} placed a ticket`).toBeDefined();
    await lostWorker?.worker.kill();
    await expect
      .poll(async () => (await presence()).find((p) => p.machine === lost)?.state, { message: `${lost} goes offline`, timeout: 60_000 })
      .toBe("offline");
    await expect
      .poll(async () => (await presence()).find((p) => p.machine === lost)?.work.map((w) => w.ticket) ?? [], { timeout: 60_000 })
      .toContain(lostTicket);
    const offline = (await server.api<Feed>("GET", "/feed")).items.filter((i) => i.kind === "machine_offline");
    expect(offline).toHaveLength(1);
    expect(offline[0]?.id).toBe("machine_offline:workers");
    expect(offline[0]?.title).toContain(lost);

    // Another is removed from Setup's list, its impact shown first.
    const gone = names.find((n) => n !== lost) ?? "";
    await go(page, "#/setup?section=remote");
    await remote.getByRole("checkbox", { name: `Choose ${gone}` }).check();
    await remote.getByRole("button", { name: "Remove chosen" }).click();
    const ask = remote.getByRole("group", { name: "Remove 1 machine?" });
    await expect(ask).toContainText(gone);
    await ask.getByRole("button", { name: "Remove 1 machine" }).click();
    await expect.poll(async () => (await server.api<{ state: string }>("GET", `/workers/${gone}`)).state, { timeout: 30_000 }).toBe("removed");

    // The conductor shows it all: one offline, one removed, the rest
    // online, and the lost worker's ticket waiting to be placed again or
    // moved on.
    await expect(remote.getByRole("status", { name: "Machines by state" })).toContainText("1 offline", { timeout: 30_000 });
    await expect(remote.getByRole("status", { name: "Machines by state" })).toContainText(`${count - 2} online`);
    const lostRow = remote.getByRole("listitem", { name: `Machine ${lost}` });
    await expect(lostRow).toContainText("Offline since");
    await expect(lostRow).toContainText(lostTicket);
  } finally {
    for (const stop of stops) await stop();
  }
});
