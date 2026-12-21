import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import { ApiError } from "@/api/client";
import type { WorkerRow } from "@/api/fleet";
import type { JoinLink, WorkerMachine } from "@/api/setup";
import type { SetupReport } from "@/api/types";
import { fakeClient } from "@/test/client";

// One server's setup, shaped as GET /setup answers.
const report: SetupReport = {
  server: "team",
  pack: "/packs/team",
  items: [
    { name: "git installed", state: "done" },
    { name: "LINEAR_API_KEY set for the tracker", state: "missing", fix: "Put LINEAR_API_KEY=<your Linear API key> in ~/.afm/team/env." },
    { name: "Server team in ~/.afm/servers.toml", state: "fixed" },
    { name: "Portal access", state: "todo", fix: "Ask for portal access." },
  ],
};

// rowOf is m as Setup's list of machines has it, online and
// building nothing.
const rowOf = (m: WorkerMachine): WorkerRow => ({ ...m, online: true, slots_busy: 0, building: [], takes_work: true, work: "takes work" });

function setup(over: Parameters<typeof fakeClient>[0] = {}) {
  const client = fakeClient({ setup: vi.fn(async () => report), ...over });
  window.location.hash = "#/setup";
  render(<App client={client} events={() => () => {}} />);
  return client;
}

describe("setup page", () => {
  it("shows each item of the server's setup with how to fix it", async () => {
    setup();
    expect(await screen.findByRole("heading", { level: 1, name: "Setup" })).toBeInTheDocument();
    const table = await screen.findByRole("table", { name: "Setup items" });
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows.map((r) => within(r).getAllByRole("cell")[0]?.textContent)).toEqual(["Missing", "To-do", "Done", "Fixed"]);
    expect(rows[0]).toHaveTextContent("LINEAR_API_KEY set for the tracker");
    expect(rows[0]).toHaveTextContent("~/.afm/team/env");
    expect(rows[1]).toHaveTextContent("Ask for portal access.");
    expect(screen.getByText(/server team/)).toHaveTextContent("/packs/team");
    expect(screen.getByRole("status")).toHaveTextContent("1 missing");
  });

  it("says when everything is set up", async () => {
    setup({ setup: vi.fn(async () => ({ server: "", pack: "", items: [{ name: "git installed", state: "done" as const }] })) });
    expect(await screen.findByRole("status")).toHaveTextContent("Everything afm checks is set up.");
    expect(screen.getByText(/the default server/)).toBeInTheDocument();
  });

  it("never says everything is set up while a row is To-do, and counts them", async () => {
    const items = [
      { name: "git installed", state: "done" as const },
      { name: "Portal access", state: "todo" as const, fix: "Ask for portal access." },
      { name: "VPN", state: "todo" as const, fix: "Turn the VPN on." },
    ];
    setup({ setup: vi.fn(async () => ({ server: "", pack: "", items })) });
    const status = await screen.findByRole("status");
    expect(status).toHaveTextContent("2 to-do.");
    expect(status).not.toHaveTextContent("Everything");
  });

  it("shows each row as its check ends, not one wait for the whole page", async () => {
    let finish: (r: SetupReport) => void = () => undefined;
    const partial: SetupReport = {
      server: "",
      pack: "",
      items: [
        { name: "git installed", state: "done" },
        { name: "Docker running", state: "checking" },
      ],
    };
    const slow = vi.fn((onProgress?: (r: SetupReport) => void) => {
      onProgress?.(partial);
      return new Promise<SetupReport>((resolve) => (finish = resolve));
    });
    setup({ setup: slow });
    const table = await screen.findByRole("table", { name: "Setup items" });
    const rowOf = (name: string) => within(table).getByText(name).closest("tr");
    expect(rowOf("git installed")).toHaveTextContent("Done");
    expect(rowOf("Docker running")).toHaveTextContent("Checking");
    expect(screen.getByRole("status")).toHaveTextContent("Checking: 1 of 2 finished.");
    expect(screen.queryByText("Checking the setup…")).not.toBeInTheDocument();
    const done: SetupReport = {
      ...partial,
      items: [
        { name: "git installed", state: "done" },
        { name: "Docker running", state: "done" },
      ],
    };
    await act(async () => finish(done));
    expect(rowOf("Docker running")).toHaveTextContent("Done");
    expect(screen.getByRole("status")).toHaveTextContent("Everything afm checks is set up.");
  });

  it("says why when the report cannot be read", async () => {
    setup({ setup: vi.fn(async () => Promise.reject(new ApiError(500, "pack gone"))) });
    expect(await screen.findByRole("alert")).toHaveTextContent("pack gone");
  });

  it("has a Remote resources section saying no machines have joined", async () => {
    setup();
    const remote = await screen.findByRole("region", { name: "Remote resources" });
    expect(await within(remote).findByText("No machines have joined.")).toBeInTheDocument();
    expect(within(remote).queryByRole("list")).not.toBeInTheDocument();
    expect(remote).toHaveTextContent("No join link yet.");
    expect(within(remote).getByRole("button", { name: "Make new" })).toBeInTheDocument();
  });

  it("shows the join link with Copy, Turn off and Make new, and the machines with their servers and Remove", async () => {
    const user = userEvent.setup();
    const on: JoinLink = {
      state: "on",
      link: "afm-join:abc",
      fingerprint: "SHA256:fp",
      addresses: ["http://127.0.0.1:7070"],
      expires_at: "2026-12-15T09:00:00Z",
      hours: 24,
    };
    const box: WorkerMachine = {
      name: "box",
      owner: "bob",
      fingerprint: "SHA256:box",
      state: "approved",
      servers: ["main"],
      servers_offered: ["main", "team"],
      server_choices: ["main", "team"],
      slots_offered: 2,
      slots_allowed: 1,
      repos_offered: ["acme/a"],
      repos_allowed: ["acme/a"],
      hours_offered: "",
      hours_allowed: "",
      afm_version: "v1",
      created_at: "2026-12-14T09:00:00Z",
      checks: [],
      history: [],
    };
    const turnOffJoinLink = vi.fn(async (): Promise<JoinLink> => ({ ...on, state: "off", link: "" }));
    const makeJoinLink = vi.fn(async () => on);
    const changeWorker = vi.fn(async () => ({ ...box, servers: [] }));
    const removeWorker = vi.fn(async () => ({ ...box, state: "removed" }));
    const removeImpact = vi.fn(async () => ({ name: "box", tickets: [], says: "box holds no ticket, so nothing comes back." }));
    setup({ joinLink: async () => on, workerBoard: async () => [rowOf(box)], turnOffJoinLink, makeJoinLink, changeWorker, removeWorker, removeImpact });
    const remote = await screen.findByRole("region", { name: "Remote resources" });
    expect(await within(remote).findByRole("textbox", { name: "Join link text" })).toHaveValue("afm-join:abc");
    expect(within(remote).getByRole("button", { name: "Copy" })).toBeInTheDocument();
    await user.click(within(remote).getByRole("button", { name: "Turn off" }));
    expect(turnOffJoinLink).toHaveBeenCalled();
    await user.click(within(remote).getByRole("button", { name: "Make new" }));
    expect(makeJoinLink).toHaveBeenCalled();
    const machine = await within(remote).findByRole("listitem", { name: "Machine box" });
    expect(machine).toHaveTextContent("serves main");
    // A server's switch saves at once.
    await user.click(within(machine).getByRole("switch", { name: "main" }));
    expect(changeWorker).toHaveBeenCalledWith("box", { servers: [] });
    // Remove first says what it affects, and asks once.
    await user.click(within(machine).getByRole("button", { name: "Remove" }));
    expect(await within(machine).findByText("box holds no ticket, so nothing comes back.")).toBeInTheDocument();
    await user.click(within(machine).getByRole("button", { name: "Remove box" }));
    expect(removeWorker).toHaveBeenCalledWith("box");
  });

  it("lets a machine that offered every server be set to serve some of them", async () => {
    const user = userEvent.setup();
    const any: WorkerMachine = {
      name: "any",
      owner: "bob",
      fingerprint: "SHA256:any",
      state: "approved",
      servers: ["*"],
      servers_offered: ["*"],
      server_choices: ["main", "team"],
      slots_offered: 1,
      slots_allowed: 1,
      repos_offered: ["acme/a"],
      repos_allowed: ["acme/a"],
      hours_offered: "",
      hours_allowed: "",
      afm_version: "v1",
      created_at: "2026-12-14T09:00:00Z",
      checks: [],
      history: [],
    };
    // The board reads the machine as the last change left it.
    let now = rowOf(any);
    const changeWorker = vi.fn(async (_: string, c: { servers?: string[] }) => {
      now = { ...now, servers: c.servers ?? now.servers };
      return now;
    });
    setup({ workerBoard: async () => [now], changeWorker });
    const remote = await screen.findByRole("region", { name: "Remote resources" });
    const machine = await within(remote).findByRole("listitem", { name: "Machine any" });
    expect(machine).toHaveTextContent("serves every server");
    await user.click(within(machine).getByRole("switch", { name: "Every server" }));
    expect(changeWorker).toHaveBeenCalledWith("any", { servers: [] });
    await user.click(await within(machine).findByRole("switch", { name: "team", checked: false }));
    expect(changeWorker).toHaveBeenLastCalledWith("any", { servers: ["team"] });
  });

  it("shows the route each worker uses and why, and its version and pack", async () => {
    const conductor = { afm: "v1.2.0", pack: "abc123" };
    setup({
      workerLinks: vi.fn(async () => ({
        listening: true,
        addresses: ["192.168.1.5:7443"],
        fingerprint: "SHA256:cond",
        firewall: 'this machine\'s firewall would block workers from reaching this conductor on port 7443: turn off "Block all incoming connections"',
        conductor,
        machines: [
          {
            machine: "ann-mbp",
            state: "online",
            addresses: ["192.168.1.20"],
            route: "192.168.1.5:7443",
            kind: "local network",
            why: "192.168.1.5:7443 over the local network answered in 2ms, the fastest of 2 routes that work",
            last_seen: "2026-12-14T10:00:00Z",
            afm_version: "v1.2.0",
            pack_version: "abc123",
            conductor,
            work: true,
          },
          {
            machine: "bob-mbp",
            state: "online",
            addresses: [],
            route: "",
            kind: "",
            why: "",
            last_seen: "",
            afm_version: "v1.1.0",
            pack_version: "old999",
            conductor,
            work: false,
            needs: "this machine runs afm v1.1.0 and the conductor afm v1.2.0",
          },
        ],
      })),
    });
    const remote = await screen.findByRole("region", { name: "Remote resources" });
    const items = await within(remote).findAllByRole("listitem");
    expect(items).toHaveLength(2);
    expect(items[0]).toHaveTextContent("ann-mbp");
    expect(items[0]).toHaveTextContent("192.168.1.5:7443 over the local network");
    expect(items[0]).toHaveTextContent("the fastest of 2 routes that work");
    expect(items[0]).toHaveTextContent("afm v1.2.0");
    expect(items[0]).toHaveTextContent("pack abc123");
    expect(items[0]).toHaveTextContent("Takes work");
    expect(items[1]).toHaveTextContent("No route yet");
    expect(items[1]).toHaveTextContent("afm v1.1.0");
    expect(items[1]).toHaveTextContent("No work: this machine runs afm v1.1.0");
    expect(remote).toHaveTextContent("Listening for workers at 192.168.1.5:7443");
    expect(remote).toHaveTextContent("SHA256:cond");
    expect(within(remote).getByRole("alert")).toHaveTextContent("Block all incoming connections");
    expect(remote).not.toHaveTextContent("No machines have joined.");
  });

  it("shows since when a worker is offline and where its work went", async () => {
    const conductor = { afm: "v1.2.0", pack: "abc123" };
    setup({
      workerLinks: vi.fn(async () => ({
        listening: true,
        addresses: ["192.168.1.5:7443"],
        fingerprint: "SHA256:cond",
        firewall: "",
        conductor,
        machines: [
          {
            machine: "ann-mbp",
            state: "offline",
            addresses: [],
            route: "",
            kind: "",
            why: "",
            last_seen: "2026-12-14T09:58:00Z",
            afm_version: "v1.2.0",
            pack_version: "abc123",
            conductor,
            work: true,
          },
        ],
      })),
      workerPresence: vi.fn(async () => [
        {
          machine: "ann-mbp",
          state: "offline",
          last_seen: "2026-12-14T09:58:00Z",
          since: "2026-12-14T10:00:00Z",
          why: "no check-in for 2m1s, past the 2m0s timeout",
          work: [
            { ticket: "DEV-1", run: 3, to: "conductor" },
            { ticket: "DEV-2", run: 3, to: "" },
          ],
        },
      ]),
    });
    const remote = await screen.findByRole("region", { name: "Remote resources" });
    const [item] = await within(remote).findAllByRole("listitem");
    if (!item) throw new Error("no machine listed");
    expect(await within(item).findByText(/Offline since/)).toHaveTextContent("Offline since");
    expect(item).toHaveTextContent("no check-in for 2m1s");
    expect(item).toHaveTextContent("DEV-1 moved to the conductor");
    expect(item).toHaveTextContent("DEV-2 waits to be placed again");
  });

  it("says why when the worker links cannot be read", async () => {
    setup({ workerLinks: vi.fn(async () => Promise.reject(new ApiError(500, "store gone"))) });
    const remote = await screen.findByRole("region", { name: "Remote resources" });
    expect(await within(remote).findByRole("alert")).toHaveTextContent("store gone");
  });

  it("is in the side menu", async () => {
    setup();
    const nav = screen.getByRole("navigation", { name: "Main" });
    expect(within(nav).getByRole("link", { name: "Setup" })).toHaveAttribute("href", "#/setup");
    await screen.findByRole("table", { name: "Setup items" });
  });
});
