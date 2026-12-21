import { existsSync } from "node:fs";
import { join } from "node:path";
import { expect, go, test } from "./fixtures";

// Worker machines: the harness starts a worker afm process beside
// the conductor, with a home, store and fakes of its own, sees it run and
// stops it. A machine joins only by the conductor's link and the
// operator's approval: the harness runs afm worker join beside a
// conductor of the flow's own, and the operator approves it from Needs you.

interface Worker {
  logText(): string;
  dir: string;
  home: string;
  url: string;
  conductor: string;
  api<T = unknown>(method: string, path: string, body?: unknown): Promise<T>;
  running(): boolean;
  stop(): Promise<void>;
}

interface Joiner {
  home: string;
  output(): string;
  waitFor(text: string, ms?: number): Promise<void>;
  exited(ms?: number): Promise<number | null>;
  stop(): Promise<void>;
}

interface Harness {
  startWorker(conductor: { url: string; home: string }, o?: { args?: string[]; ready?: (w: Worker) => boolean }): Promise<Worker>;
  start(o?: { workers?: boolean }): Promise<Conductor>;
  joinWorker(conductor: { url: string; home: string }, link: string, o: { name: string; push: string[] }): Promise<Joiner>;
}

// Conductor is a throwaway afm serve of the flow's own, listening for
// workers when started with workers.
interface Conductor {
  dir: string;
  url: string;
  home: string;
  api<T = unknown>(method: string, path: string, body?: unknown): Promise<T>;
  signInURL(): Promise<string>;
  seedMachine(seeder: string, spec: string): void;
  stop(): Promise<void>;
}

interface Machine {
  name: string;
  state: string;
  fingerprint: string;
  servers: string[];
  repos_allowed: string[];
}

interface Links {
  listening: boolean;
  addresses: string[];
  fingerprint: string;
  conductor: { afm: string; pack: string };
  machines: { machine: string; route: string; why: string; afm_version: string; work: boolean }[];
}

// The harness is an ES module, which Playwright's compiled tests load only
// by import().
const harness = async () => (await import("./harness/server.mjs")) as unknown as Harness;

test("a worker afm process starts beside the conductor, runs on its own home and fakes, and stops", async ({ afm, page }) => {
  const worker = await (await harness()).startWorker({ url: afm.url, home: afm.home });
  try {
    expect(worker.running()).toBe(true);
    expect(worker.conductor).toBe(afm.url);
    expect(worker.url).not.toBe(afm.url);
    expect(worker.home).not.toBe(afm.home);
    for (const fake of ["claude", "gh"]) expect(existsSync(join(worker.dir, "bin", fake))).toBe(true);
    // It answers as an afm of its own.
    const info = await worker.api<{ version: string }>("GET", "/server");
    expect(info.version).toBeTruthy();
    // No machine has joined the shared conductor: its Setup says so, and
    // its API lists none.
    await go(page, "#/setup?section=remote");
    const remote = page.getByRole("region", { name: "Remote resources" });
    await expect(remote).toContainText("No machines have joined.");
    expect(await afm.api<Machine[]>("GET", "/workers")).toEqual([]);
  } finally {
    await worker.stop();
  }
  expect(worker.running()).toBe(false);
  await expect(worker.api("GET", "/server")).rejects.toThrow();
});

test("a machine joins by the link: its request waits in Needs you with the recommendation, is approved with one repo removed, shows in Setup with its servers, connects over the link, and Make new turns the old link off", async ({
  context,
}) => {
  test.setTimeout(180_000);
  const h = await harness();
  // A conductor of the flow's own, listening for workers, so the shared one
  // keeps no machine. It keeps a second project, so the machine offers two
  // repos.
  const server = await h.start({ workers: true });
  const joiners: Joiner[] = [];
  let connected: Worker | undefined;
  const page = await context.newPage();
  try {
    await server.api("POST", "/projects", {
      name: "gizmos",
      pack: "",
      options: { Repo: join(server.dir, "widgets"), GitHubRepo: "acme/gizmos", Base: "main", Remote: "origin", Team: "DEV", Checks: ["make test"] },
    });
    await page.goto(await server.signInURL());
    await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible();

    // The operator makes a join link in Setup.
    await go(page, "#/setup?section=remote");
    const remote = page.getByRole("region", { name: "Remote resources" });
    await expect(remote).toContainText("No machines have joined.");
    await remote.getByRole("button", { name: "Make new" }).click();
    const text = remote.getByRole("textbox", { name: "Join link text" });
    await expect(text).toHaveValue(/^afm-join:/);
    const link = await text.inputValue();
    // The link names the workers port, which other machines reach, at each
    // address the link to workers has; never the API, which is loopback alone.
    const made = await server.api<{ addresses: string[] }>("GET", "/workers/link");
    const listening = await server.api<Links>("GET", "/workers/links");
    expect(made.addresses).toEqual(listening.addresses.map((a) => `http://${a}`));
    expect(made.addresses).not.toContain(server.url);

    // The machine's owner joins with it; its checks pass, and it waits.
    const box = await h.joinWorker(server, link, { name: "box", push: ["acme/widgets", "acme/gizmos"] });
    joiners.push(box);
    await box.waitFor("Waiting for the operator to approve it");
    expect(box.output()).not.toContain("MISS");

    // Its request waits in Needs you as a recommendation, with the figures.
    await go(page, "#/needs");
    await page.getByRole("list", { name: "Waiting on you" }).getByRole("button", { name: /^Machine box/ }).click();
    const item = page.getByRole("region", { name: /^Details: Machine box/ });
    await expect(item).toContainText("afm proposes");
    await expect(item).toContainText("check Docker (ok): running with 16384 MB");
    await expect(item).toContainText("check GitHub push access (ok)");
    const gizmos = item.getByRole("checkbox", { name: "acme/gizmos" });
    await expect(gizmos).toBeChecked();
    await expect(item.getByRole("checkbox", { name: "acme/widgets" })).toBeChecked();

    // The operator approves it with acme/gizmos taken out.
    await gizmos.uncheck();
    await item.getByRole("button", { name: "Approve, recommended" }).click();
    expect(await box.exited()).toBe(0);
    expect(box.output()).toContain("Approved by");
    const approved = await server.api<Machine>("GET", "/workers/box");
    expect(approved.state).toBe("approved");
    expect(approved.repos_allowed).toEqual(["acme/widgets"]);

    // Setup lists it with the servers chosen.
    await go(page, "#/setup?section=remote");
    const row = remote.getByRole("listitem", { name: "Machine box" });
    await expect(row).toContainText("repos acme/widgets ·");
    await expect(row.getByTestId("serves-box")).toHaveText(approved.servers.includes("*") ? "every server" : approved.servers.join(", "));
    expect(approved.servers.length).toBeGreaterThan(0);

    // One key on each end: the join link names the key the link to workers
    // shows, and the machine is kept under the key it links with,
    // so afm worker connect with that key reaches the conductor it joined.
    const links = await server.api<Links>("GET", "/workers/links");
    await expect(remote).toContainText(`Conductor fingerprint ${links.fingerprint}`);
    const route = links.addresses[0] ?? "";
    connected = await h.startWorker(server, {
      args: ["worker", "connect", "--name", "box", "--conductor", route, "--fingerprint", links.fingerprint, "--key", join(box.home, ".afm", "link", "worker.key"), "--every", "200ms"],
      ready: (w) => /fingerprint=SHA256:/.test(w.logText()),
    });
    expect(/fingerprint=(SHA256:[A-Za-z0-9+/]+)/.exec(connected.logText())?.[1]).toBe(approved.fingerprint);
    await expect
      .poll(async () => (await server.api<Links>("GET", "/workers/links")).machines.find((m) => m.machine === "box")?.route ?? "", { timeout: 30_000 })
      .toBe(route);

    // Make new gives a link, and making another turns it off. A machine
    // with the turned-off link, or the used one, is refused with a message
    // saying so, and sends nothing.
    await remote.getByRole("button", { name: "Make new" }).click();
    await expect(text).toHaveValue(/^afm-join:/);
    await expect(text).not.toHaveValue(link);
    const second = await text.inputValue();
    await remote.getByRole("button", { name: "Make new" }).click();
    await expect(text).not.toHaveValue(second);
    for (const [old, name, says] of [
      [second, "box2", "this join link was turned off"],
      [link, "box3", "this join link was used already, by box"],
    ] as const) {
      const refused = await h.joinWorker(server, old, { name, push: ["acme/widgets"] });
      joiners.push(refused);
      expect(await refused.exited()).toBe(1);
      expect(refused.output()).toContain("The conductor refused the link: " + says);
      expect(refused.output()).toContain("nothing was sent to the conductor");
    }
    const names = (await server.api<Machine[]>("GET", "/workers")).map((m) => m.name);
    expect(names).toEqual(["box"]);
  } finally {
    await connected?.stop();
    for (const j of joiners) await j.stop();
    await page.close();
    await server.stop();
  }
});

// A worker afm process links to a conductor of its own over TLS, each end
// checking the other's key; once its key is approved it reports its
// addresses, route and versions, and Setup shows the route it uses and why,
// with its afm and pack.
test("Setup shows the route each worker uses and why, and its version and pack", async ({ afm, context }) => {
  const h = await harness();
  const conductor = await h.start({ workers: true });
  let worker: Worker | undefined;
  try {
    const links = await conductor.api<Links>("GET", "/workers/links");
    expect(links.listening).toBe(true);
    expect(links.fingerprint).toMatch(/^SHA256:/);
    const route = links.addresses[0] ?? "";
    worker = await h.startWorker(conductor, {
      args: ["worker", "connect", "--name", "ann-mbp", "--conductor", route, "--fingerprint", links.fingerprint, "--every", "200ms"],
      ready: (w) => /fingerprint=SHA256:/.test(w.logText()),
    });
    const key = /fingerprint=(SHA256:[A-Za-z0-9+/]+)/.exec(worker.logText())?.[1] ?? "";
    expect(key).not.toBe(links.fingerprint);
    // Its key is not approved yet, so the conductor refuses it.
    await expect.poll(() => worker?.logText() ?? "", { timeout: 15_000 }).toContain("could not reach its conductor");
    expect((await conductor.api<Links>("GET", "/workers/links")).machines).toHaveLength(0);
    // Approved, it connects, and the conductor records its route.
    conductor.seedMachine(afm.seeder, `ann-mbp=${key}`);
    await expect
      .poll(async () => (await conductor.api<Links>("GET", "/workers/links")).machines[0]?.route ?? "", { timeout: 30_000 })
      .toBe(route);
    const page = await context.newPage();
    try {
      await page.goto(await conductor.signInURL());
      await go(page, "#/setup?section=remote");
      const remote = page.getByRole("region", { name: "Remote resources" });
      await expect(remote).toContainText(`Listening for workers at ${route}`);
      const item = remote.getByRole("listitem").filter({ hasText: "ann-mbp" });
      await expect(item).toContainText(`Route: ${route} on this machine`);
      await expect(item).toContainText("Why:");
      await expect(item).toContainText("the only route that works");
      await expect(item).toContainText(`afm ${links.conductor.afm}`);
      await expect(item).toContainText(`pack ${links.conductor.pack || "(none)"}`);
      await expect(item).toContainText("Takes work");
    } finally {
      await page.close();
    }
  } finally {
    await worker?.stop();
    await conductor.stop();
  }
});
