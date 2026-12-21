import { join } from "node:path";
import type { BrowserContext, Locator, Page } from "@playwright/test";
import { expect, go, test } from "./fixtures";

// Setup's remote resources screens, against a conductor of the
// flow's own with a worker afm process beside it: a machine joins by the
// link and is approved, its worker process connects over the link, and the
// seed puts it online building a ticket with figures and step times
// The same flow runs with the
// mouse, by keyboard alone, and in a narrow window.

interface Worker {
  logText(): string;
  stop(): Promise<void>;
}

interface Joiner {
  home: string;
  waitFor(text: string, ms?: number): Promise<void>;
  exited(ms?: number): Promise<number | null>;
  stop(): Promise<void>;
}

interface Conductor {
  dir: string;
  url: string;
  home: string;
  api<T = unknown>(method: string, path: string, body?: unknown): Promise<T>;
  signInURL(): Promise<string>;
  seedMachineWork(seeder: string, name: string): void;
  finishMachineWork(seeder: string, name: string): void;
  plan(keys: string[], o?: { allowDevBuild?: boolean }): Promise<{ id: number }>;
  stop(): Promise<void>;
}

interface Harness {
  start(o?: { workers?: boolean }): Promise<Conductor>;
  startWorker(conductor: { url: string; home: string }, o?: { args?: string[]; ready?: (w: Worker) => boolean }): Promise<Worker>;
  joinWorker(conductor: { url: string; home: string }, link: string, o: { name: string; push: string[] }): Promise<Joiner>;
}

interface Machine {
  state: string;
  servers: string[];
  slots_allowed: number;
  slots_offered: number;
}

interface Timings {
  tickets: { ticket: string; machine: string; done: boolean; steps: { step: string }[] }[];
}

const harness = async () => (await import("./harness/server.mjs")) as unknown as Harness;

// Press is how a flow presses a control: a click, or by keyboard alone,
// tabbing to it and pressing Space.
type Press = (l: Locator) => Promise<void>;

const click: Press = (l) => l.click();

// byKeyboard tabs to l, at most 400 presses, and presses Space on it, so
// every control the flow uses is shown reachable and usable by keyboard.
function byKeyboard(page: Page): Press {
  return async (l) => {
    await expect(l).toBeVisible();
    await expect(l).toBeEnabled();
    for (let i = 0; i < 400; i++) {
      if (await l.evaluate((el) => el === document.activeElement)) {
        await page.keyboard.press("Space");
        return;
      }
      await page.keyboard.press("Tab");
    }
    throw new Error(`could not tab to ${l.toString()}`);
  };
}

// joined is a conductor of the flow's own with machine box joined by the
// link, approved, its worker process connected beside it, and its work
// seeded; and a page signed in to it on Setup's remote resources.
async function joined(context: BrowserContext, seeder: string) {
  const h = await harness();
  const server = await h.start({ workers: true });
  const stops: (() => Promise<void>)[] = [() => server.stop()];
  const page = await context.newPage();
  stops.unshift(() => page.close());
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
        "--key", join(box.home, ".afm", "link", "worker.key"), "--every", "200ms"],
      ready: (w) => /fingerprint=SHA256:/.test(w.logText()),
    });
    stops.unshift(() => worker.stop());
    server.seedMachineWork(seeder, "box");
    await page.goto(await server.signInURL());
    await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible();
    await go(page, "#/setup?section=remote");
  } catch (err) {
    for (const stop of stops) await stop();
    throw err;
  }
  return {
    server,
    page,
    close: async () => {
      for (const stop of stops) await stop();
    },
  };
}

// remoteFlow is every remote resources action once, pressed with press:
// the row, a server switch and Undo, the slots stepper, the panel with its
// tickets, charts and step timings, Remove's impact, Drain until the
// running work finishes and the machine is paused, Pause, and Remove.
async function remoteFlow(page: Page, server: Conductor, seeder: string, press: Press) {
  const remote = page.getByRole("region", { name: "Remote resources" });
  const row = remote.getByRole("listitem", { name: "Machine box" });
  await expect(row.getByTestId("state-box")).toHaveText("online");
  await expect(row.getByRole("img", { name: "online now" })).toBeVisible();
  await expect(row).toContainText("Builds: DEV-91");
  await expect(row.getByTestId("slots-box")).toContainText("1 of");
  await expect(row.getByTestId("work-box")).toContainText(/Getting work|Not getting work/);
  await expect(row).toContainText("last seen");

  // A server switch saves at once and says so; Undo puts it back.
  const before = await server.api<Machine>("GET", "/workers/box");
  const servers = row.getByRole("group", { name: "Servers it serves" }).getByRole("switch").first();
  await expect(servers).toHaveAttribute("title", /^Turn (on|off) /);
  await press(servers);
  const status = row.getByRole("status", { name: "Last change to box" });
  await expect(status).toContainText("Saved: box");
  await expect.poll(async () => (await server.api<Machine>("GET", "/workers/box")).servers).not.toEqual(before.servers);
  await press(status.getByRole("button", { name: "Undo" }));
  await expect(status).toContainText("Undone: box");
  await expect.poll(async () => (await server.api<Machine>("GET", "/workers/box")).servers).toEqual(before.servers);

  // The slots stepper saves each step at once, within what it offered.
  const fewer = row.getByRole("button", { name: "One slot fewer for box" });
  const more = row.getByRole("button", { name: "One slot more for box" });
  const slots = before.slots_allowed;
  await press(slots > 0 ? fewer : more);
  const stepped = slots > 0 ? slots - 1 : slots + 1;
  await expect(row.getByRole("status", { name: "Last change to box" })).toContainText(`box may build ${stepped} ticket`);
  await expect.poll(async () => (await server.api<Machine>("GET", "/workers/box")).slots_allowed).toBe(stepped);
  await press(slots > 0 ? more : fewer);
  await expect.poll(async () => (await server.api<Machine>("GET", "/workers/box")).slots_allowed).toBe(slots);

  // The panel opens in place: its live ticket opens in place with its
  // steps, its charts and history show, and its step timings and speed.
  await press(row.getByRole("button", { name: "Open panel" }));
  const panel = row.getByRole("region", { name: "Panel: box" });
  await press(panel.getByRole("button", { name: "DEV-91" }));
  const ticket = panel.getByRole("region", { name: "Ticket DEV-91" });
  await expect(ticket.getByRole("table", { name: "Steps of DEV-91" })).toContainText("Stack up");
  await expect(panel.getByRole("img", { name: /^Slots in use over the last day/ })).toBeVisible();
  await expect(panel.getByRole("img", { name: /^Free memory over the last day/ })).toBeVisible();
  await expect(panel.getByRole("list", { name: "History of box" })).toContainText("approved by e2e");
  await expect(panel.getByRole("table", { name: "Step timings on box" })).toContainText("DEV-92");
  await expect(panel.getByRole("list", { name: "Speed per repo" })).toContainText("acme/widgets: 12 min a ticket on box");
  await press(row.getByRole("button", { name: "Close panel" }));

  // Remove first says what it affects; Keep it leaves it.
  await press(row.getByRole("button", { name: "Remove" }));
  const ask = row.getByRole("group", { name: "Remove box?" });
  await expect(ask).toContainText("box stops building DEV-91");
  await press(ask.getByRole("button", { name: "Keep it" }));
  await expect(ask).toHaveCount(0);

  // Drain: the running work goes on, then the machine is paused, and the
  // list shows it without a reload.
  await expect(row.getByRole("button", { name: "Drain" })).toHaveAttribute("title", /finishes the tickets it builds/);
  await press(row.getByRole("button", { name: "Drain" }));
  await expect(row.getByTestId("state-box")).toHaveText("draining");
  await expect(row).toContainText("Builds: DEV-91");
  // afm pauses only a working machine, so a draining one offers no Pause.
  await expect(row.getByRole("button", { name: "Pause" })).toHaveCount(0);
  server.finishMachineWork(seeder, "box");
  await expect(row.getByTestId("state-box")).toHaveText("paused", { timeout: 30_000 });
  await expect(row).toContainText("Builds: nothing now");
  await expect(row.getByRole("img", { name: "not online" })).toBeVisible();

  // Resume puts it back online; Pause pauses it in one press.
  await press(row.getByRole("button", { name: "Resume" }));
  await expect(row.getByTestId("state-box")).toHaveText("online");
  await press(row.getByRole("button", { name: "Pause" }));
  await expect(row.getByTestId("state-box")).toHaveText("paused");
  expect((await server.api<Machine>("GET", "/workers/box")).state).toBe("paused");

  // Remove, asked once, removes it.
  await press(row.getByRole("button", { name: "Remove" }));
  await expect(ask).toContainText("box holds no ticket");
  await press(ask.getByRole("button", { name: "Remove box" }));
  await expect(row.getByTestId("state-box")).toHaveText("removed");
  expect((await server.api<Machine>("GET", "/workers/box")).state).toBe("removed");
}

test("Setup's remote resources: a machine's row, its settings saved at once with Undo, its panel, Drain, Pause and Remove", async ({ afm, context }) => {
  test.setTimeout(240_000);
  const { server, page, close } = await joined(context, afm.seeder);
  try {
    await remoteFlow(page, server, afm.seeder, click);
  } finally {
    await close();
  }
});

test("Setup's remote resources work by keyboard alone", async ({ afm, context }) => {
  test.setTimeout(300_000);
  const { server, page, close } = await joined(context, afm.seeder);
  try {
    await remoteFlow(page, server, afm.seeder, byKeyboard(page));
  } finally {
    await close();
  }
});

test("Setup's remote resources work in a narrow window", async ({ afm, context }) => {
  test.setTimeout(240_000);
  const { server, page, close } = await joined(context, afm.seeder);
  try {
    await page.setViewportSize({ width: 375, height: 800 });
    const row = page.getByRole("listitem", { name: "Machine box" });
    await expect(row).toBeVisible();
    // The row fits the window: nothing runs off its right edge.
    const fits = async () => {
      const box = await row.boundingBox();
      return box !== null && box.x >= 0 && box.x + box.width <= 375;
    };
    expect(await fits()).toBe(true);
    await remoteFlow(page, server, afm.seeder, click);
    expect(await fits()).toBe(true);
  } finally {
    await close();
  }
});

// afm records each step's time for a ticket built on the conductor, and
// shows it beside the machines; a worker's are in its panel (above).
test("a ticket built on the conductor has its step timings recorded and shown, beside a worker's", async ({ afm, context }) => {
  test.setTimeout(240_000);
  const { server, page, close } = await joined(context, afm.seeder);
  try {
    const run = await server.plan(["DEV-1"], { allowDevBuild: true });
    await server.api("POST", `/runs/${run.id}/plan/approve`, { by: "e2e" });
    const local = async () => (await server.api<Timings>("GET", "/workers/conductor/timings")).tickets.find((t) => t.ticket === "DEV-1");
    await expect
      .poll(async () => (await local())?.steps.map((s) => s.step) ?? [], { timeout: 120_000, message: "DEV-1's steps on the conductor" })
      .toEqual(expect.arrayContaining(["start", "stack", "build"]));
    expect((await local())?.machine).toBe("conductor");
    const all = await server.api<Timings>("GET", "/workers/timings");
    expect(all.tickets.find((t) => t.ticket === "DEV-92")).toMatchObject({ machine: "box", done: true });
    const remote = page.getByRole("region", { name: "Remote resources" });
    await remote.getByText("Step timings of tickets built on this machine (the conductor)").click();
    await expect(remote.getByRole("table", { name: "Step timings on the conductor" })).toContainText("DEV-1");
    await server.api(`POST`, `/runs/${run.id}/stop`, { by: "e2e" }).catch(() => undefined);
  } finally {
    await close();
  }
});
