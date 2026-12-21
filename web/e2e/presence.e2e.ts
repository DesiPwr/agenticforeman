import { join } from "node:path";
import { expect, go, test } from "./fixtures";

// A worker going offline, against a conductor of the flow's own
// with a worker afm process beside it: the machine joins by the link and
// is approved, its worker process connects and checks in, and the seed
// stands in for a lease on a ticket with no build of this conductor's
// waiting on it (a build that waits is placed again by the scheduler, which
// records where it went; the Go tests cover that). The worker is then
// killed, so it cannot say it is going away; past the conductor's timeout
// the conductor marks it offline, Needs you shows one item, its ticket is
// taken back to be placed again, and Setup's list says since when and what
// happened to its work.

interface Worker {
  logText(): string;
  kill(): Promise<void>;
  stop(): Promise<void>;
}

interface Joiner {
  home: string;
  waitFor(text: string, ms?: number): Promise<void>;
  exited(ms?: number): Promise<number | null>;
  stop(): Promise<void>;
}

interface Conductor {
  api<T = unknown>(method: string, path: string, body?: unknown): Promise<T>;
  signInURL(): Promise<string>;
  seedMachineWork(seeder: string, name: string): void;
  stop(): Promise<void>;
}

interface Harness {
  start(o?: { workers?: boolean; workerTimeout?: string }): Promise<Conductor>;
  startWorker(conductor: Conductor, o?: { args?: string[]; ready?: (w: Worker) => boolean }): Promise<Worker>;
  joinWorker(conductor: Conductor, link: string, o: { name: string; push: string[] }): Promise<Joiner>;
}

interface Presence {
  machine: string;
  state: string;
  since: string;
  why: string;
  work: { ticket: string; run: number; to: string }[];
}

interface FeedItem {
  id: string;
  kind: string;
  title: string;
}

const harness = async () => (await import("./harness/server.mjs")) as unknown as Harness;

// The ticket the seed has box build (internal/e2eseed's WorkerTicket).
const ticket = "DEV-91";

test("a worker that goes silent is marked offline once, its ticket is taken back, and Setup says since when", async ({ afm, context }) => {
  test.setTimeout(240_000);
  const h = await harness();
  const server = await h.start({ workers: true, workerTimeout: "4s" });
  const stops: (() => Promise<void>)[] = [() => server.stop()];
  try {
    const made = await server.api<{ link: string }>("POST", "/workers/link", { by: "e2e" });
    const box = await h.joinWorker(server, made.link, { name: "box", push: ["acme/widgets"] });
    stops.unshift(() => box.stop());
    await box.waitFor("Waiting for the operator to approve it");
    await server.api("POST", "/workers/box/approve", { by: "e2e" });
    expect(await box.exited()).toBe(0);
    const links = await server.api<{ addresses: string[]; fingerprint: string }>("GET", "/workers/links");
    const worker = await h.startWorker(server, {
      args: ["worker", "connect", "--name", "box", "--conductor", links.addresses[0] ?? "", "--fingerprint", links.fingerprint,
        "--key", join(box.home, ".afm", "link", "worker.key"), "--every", "200ms", "--check-in-every", "500ms"],
      ready: (w) => /fingerprint=SHA256:/.test(w.logText()),
    });
    stops.unshift(() => worker.stop());
    const presence = async () => (await server.api<Presence[]>("GET", "/workers/presence")).find((p) => p.machine === "box");

    // Its check-ins bring it online; then it builds a ticket.
    await expect.poll(async () => (await presence())?.state, { message: "box checks in", timeout: 30_000 }).toBe("online");
    server.seedMachineWork(afm.seeder, "box");

    // Killed, it says nothing more; past the timeout it is offline.
    await worker.kill();
    await expect.poll(async () => (await presence())?.state, { message: "box goes offline", timeout: 60_000 }).toBe("offline");
    const p = await presence();
    expect(p?.why).toMatch(/no check-in/);
    expect(p?.work).toEqual([expect.objectContaining({ ticket, to: "" })]);

    // Needs you shows one item for it, naming the ticket taken back.
    const items = (await server.api<{ items: FeedItem[] }>("GET", "/feed")).items.filter((it) => it.kind === "machine_offline");
    expect(items).toHaveLength(1);
    const item = items[0] as FeedItem;
    const page = await context.newPage();
    stops.unshift(() => page.close());
    await page.goto(await server.signInURL());
    await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible();
    await go(page, "#/needs");
    const waiting = page.getByRole("list", { name: "Waiting on you" });
    const row = waiting.getByRole("listitem").filter({ has: page.getByText(item.title, { exact: true }) });
    await expect(row).toHaveCount(1);
    await row.getByRole("button", { name: new RegExp(`^${item.title}`) }).click();
    await expect(row.getByRole("region", { name: `Details: ${item.title}` })).toContainText(ticket);

    // Setup's list says since when, why, and that the ticket was taken back.
    await go(page, "#/setup?section=remote");
    const machine = page.getByRole("region", { name: "Remote resources" }).getByRole("listitem", { name: "Machine box" });
    await expect(machine.getByTestId("state-box")).toHaveText("offline");
    await expect(machine).toContainText("Offline since");
    await expect(machine).toContainText("no check-in");
    await expect(machine).toContainText(`${ticket} waits to be placed again`);

    // Still one item, a while later.
    await new Promise((ok) => setTimeout(ok, 3000));
    expect((await server.api<{ items: FeedItem[] }>("GET", "/feed")).items.filter((it) => it.kind === "machine_offline")).toHaveLength(1);
  } finally {
    for (const stop of stops) await stop();
  }
});
