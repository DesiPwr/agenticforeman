import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { ApiError } from "@/api/client";
import type { WorkerRow } from "@/api/fleet";
import { fakeClient } from "@/test/client";
import { RemoteResources } from "./RemoteResources";

// The remote resources list stays usable with many machines.

const machine = (name: string, over: Partial<WorkerRow> = {}): WorkerRow => ({
  name,
  owner: "ann",
  fingerprint: `SHA256:${name}`,
  state: "online",
  servers: ["main"],
  servers_offered: ["main", "team"],
  server_choices: ["main", "team"],
  slots_offered: 4,
  slots_allowed: 4,
  repos_offered: ["acme/a"],
  repos_allowed: ["acme/a"],
  hours_offered: "",
  hours_allowed: "",
  afm_version: "v1",
  created_at: "2026-12-14T09:00:00Z",
  last_seen: "2026-12-14T10:00:00Z",
  checks: [],
  history: [],
  online: true,
  slots_busy: 0,
  building: [],
  takes_work: true,
  work: "takes work",
  ...over,
});

const many = (): WorkerRow[] => [
  machine("delta", { slots_busy: 3, building: [{ ticket: "DEV-4", run: 1, since: "" }] }),
  machine("alpha", { state: "paused", online: false, servers: ["team"] }),
  machine("charlie", { slots_busy: 1, servers: ["*"], building: [{ ticket: "DEV-3", run: 1, since: "" }] }),
  machine("bravo", { state: "offline", online: false, slots_allowed: 2 }),
  machine("echo", { slots_busy: 2 }),
];

const names = () =>
  within(screen.getByRole("list", { name: "Machines" }))
    .getAllByRole("listitem")
    .filter((li) => li.getAttribute("aria-label")?.startsWith("Machine "))
    .map((li) => li.getAttribute("aria-label")?.slice("Machine ".length));

async function shown(rows: WorkerRow[], over = {}) {
  const user = userEvent.setup();
  const client = fakeClient({ workerBoard: async () => rows, ...over });
  render(<RemoteResources client={client} every={60_000} />);
  await screen.findByRole("listitem", { name: `Machine ${rows[0]?.name}` });
  return { user, client };
}

describe("RemoteResources with many machines", () => {
  it("counts the machines in each state", async () => {
    await shown(many());
    expect(screen.getByRole("status", { name: "Machines by state" })).toHaveTextContent("3 online, 1 paused, 1 offline");
  });

  it("sorts by name, state, server and free capacity", async () => {
    const { user } = await shown(many());
    const sort = screen.getByRole("combobox", { name: "Sort machines by" });
    expect(names()).toEqual(["alpha", "bravo", "charlie", "delta", "echo"]);
    await user.selectOptions(sort, "free");
    // Most free first: alpha 4, charlie 3, bravo 2, echo 2, delta 1.
    expect(names()).toEqual(["alpha", "charlie", "bravo", "echo", "delta"]);
    await user.selectOptions(sort, "state");
    expect(names()).toEqual(["bravo", "charlie", "delta", "echo", "alpha"]);
    await user.selectOptions(sort, "server");
    expect(names()).toEqual(["charlie", "bravo", "delta", "echo", "alpha"]);
  });

  it("filters by state and by server, a machine serving every server shown for each", async () => {
    const { user } = await shown(many());
    await user.selectOptions(screen.getByRole("combobox", { name: "Show state" }), "online");
    expect(names()).toEqual(["charlie", "delta", "echo"]);
    await user.selectOptions(screen.getByRole("combobox", { name: "Show state" }), "");
    await user.selectOptions(screen.getByRole("combobox", { name: "Show server" }), "team");
    expect(names()).toEqual(["alpha", "charlie"]);
    const servers = within(screen.getByRole("combobox", { name: "Show server" })).getAllByRole("option").map((o) => o.textContent);
    expect(servers).toEqual(["All servers", "Serves every server", "main", "team"]);
  });

  it("filters by free capacity: machines with a slot free, or with none", async () => {
    // delta and echo have every slot busy; the rest have some free.
    const rows = many().map((r) => (r.name === "delta" ? { ...r, slots_busy: 4 } : r.name === "echo" ? { ...r, slots_busy: 4 } : r));
    const { user } = await shown(rows);
    const capacity = screen.getByRole("combobox", { name: "Show free capacity" });
    await user.selectOptions(capacity, "free");
    expect(names()).toEqual(["alpha", "bravo", "charlie"]);
    await user.selectOptions(capacity, "full");
    expect(names()).toEqual(["delta", "echo"]);
    await user.selectOptions(screen.getByRole("combobox", { name: "Show state" }), "paused");
    expect(screen.queryAllByRole("listitem").filter((li) => li.getAttribute("aria-label")?.startsWith("Machine "))).toHaveLength(0);
    await user.selectOptions(capacity, "");
    expect(names()).toEqual(["alpha"]);
  });

  it("pauses the chosen machines only after showing what it does to their tickets", async () => {
    const pauseWorker = vi.fn(async (name: string) => machine(name, { state: "paused" }));
    const { user } = await shown(many(), { pauseWorker });
    await user.click(screen.getByRole("checkbox", { name: "Choose delta" }));
    await user.click(screen.getByRole("checkbox", { name: "Choose charlie" }));
    await user.click(screen.getByRole("checkbox", { name: "Choose alpha" }));
    await user.click(screen.getByRole("button", { name: "Pause chosen" }));
    expect(pauseWorker).not.toHaveBeenCalled();
    const ask = screen.getByRole("group", { name: "Pause 2 machines?" });
    expect(ask).toHaveTextContent("charlie: DEV-3 comes back to the conductor");
    expect(ask).toHaveTextContent("delta: DEV-4 comes back to the conductor");
    expect(ask).toHaveTextContent("Left out: alpha is paused");
    await user.click(within(ask).getByRole("button", { name: "Pause 2 machines" }));
    await waitFor(() => expect(screen.queryByRole("group", { name: "Pause 2 machines?" })).not.toBeInTheDocument());
    expect(pauseWorker.mock.calls.map((c) => c[0]).sort()).toEqual(["charlie", "delta"]);
  });

  it("drains every shown machine chosen at once, and Keep them changes nothing", async () => {
    const drainWorker = vi.fn(async (name: string) => machine(name, { state: "draining" }));
    const { user } = await shown(many(), { drainWorker });
    await user.selectOptions(screen.getByRole("combobox", { name: "Show state" }), "online");
    await user.click(screen.getByRole("checkbox", { name: "Choose all shown" }));
    await user.click(screen.getByRole("button", { name: "Drain chosen" }));
    const ask = screen.getByRole("group", { name: "Drain 3 machines?" });
    expect(ask).toHaveTextContent("They finish the tickets they build, take no new ones, then pause");
    await user.click(within(ask).getByRole("button", { name: "Keep them" }));
    expect(drainWorker).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Drain chosen" }));
    await user.click(within(screen.getByRole("group", { name: "Drain 3 machines?" })).getByRole("button", { name: "Drain 3 machines" }));
    await waitFor(() => expect(drainWorker).toHaveBeenCalledTimes(3));
  });

  it("shows what removing each machine affects first, and says which failed", async () => {
    const removeImpact = vi.fn(async (name: string) => ({ name, tickets: [], says: `Removing ${name} takes back its work.` }));
    const removeWorker = vi.fn(async (name: string) => {
      if (name === "bravo") throw new ApiError(409, "bravo is busy");
      return machine(name, { state: "removed" });
    });
    const { user } = await shown(many(), { removeImpact, removeWorker });
    await user.click(screen.getByRole("checkbox", { name: "Choose bravo" }));
    await user.click(screen.getByRole("checkbox", { name: "Choose echo" }));
    await user.click(screen.getByRole("button", { name: "Remove chosen" }));
    const ask = await screen.findByRole("group", { name: "Remove 2 machines?" });
    expect(ask).toHaveTextContent("Removing bravo takes back its work.");
    expect(ask).toHaveTextContent("Removing echo takes back its work.");
    expect(removeWorker).not.toHaveBeenCalled();
    await user.click(within(ask).getByRole("button", { name: "Remove 2 machines" }));
    expect(await screen.findByText(/bravo: bravo is busy/)).toBeInTheDocument();
    expect(removeWorker).toHaveBeenCalledTimes(2);
  });
});
