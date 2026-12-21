import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { ApiError } from "@/api/client";
import type { WorkerPanel, WorkerRow } from "@/api/fleet";
import type { WorkerAllowance } from "@/api/setup";
import { fakeClient } from "@/test/client";
import { RemoteResources } from "./RemoteResources";

const box = (over: Partial<WorkerRow> = {}): WorkerRow => ({
  name: "box",
  owner: "ann",
  fingerprint: "SHA256:box",
  state: "online",
  servers: ["main"],
  servers_offered: ["main", "team"],
  server_choices: ["main", "team"],
  slots_offered: 3,
  slots_allowed: 2,
  repos_offered: ["acme/a", "acme/b"],
  repos_allowed: ["acme/a"],
  hours_offered: "",
  hours_allowed: "",
  afm_version: "v1",
  created_at: "2026-12-14T09:00:00Z",
  last_seen: "2026-12-14T10:00:00Z",
  checks: [],
  history: [{ by: "ann", what: "approved", detail: "servers main", at: "2026-12-14T09:01:00Z" }],
  online: true,
  slots_busy: 1,
  building: [{ ticket: "DEV-7", run: 4, since: "2026-12-14T09:30:00Z" }],
  takes_work: true,
  work: "takes work: 1 of 2 slots free, for acme/a",
  ...over,
});

// fleet is a conductor holding box, changed by each call as afm's is.
function fleet(start: WorkerRow = box()) {
  let row = start;
  const changeWorker = vi.fn(async (_: string, c: WorkerAllowance) => {
    if (c.hours === "Mon-Fri 22:00-23:00") throw new ApiError(400, 'hours "Mon-Fri 22:00-23:00", outside the "Mon-Fri 09:00-18:00" it offered');
    row = {
      ...row,
      servers: c.servers ?? row.servers,
      slots_allowed: c.slots ?? row.slots_allowed,
      repos_allowed: c.repos ?? row.repos_allowed,
      hours_allowed: c.hours ?? row.hours_allowed,
    };
    return row;
  });
  const pauseWorker = vi.fn(async () => (row = { ...row, state: "paused", online: false, building: [], slots_busy: 0, takes_work: false, work: "paused: it takes no work until you resume it" }));
  const drainWorker = vi.fn(async () => (row = { ...row, state: "draining", takes_work: false, work: "draining: it finishes the ticket it holds, then pauses" }));
  const resumeWorker = vi.fn(async () => (row = { ...row, state: "online", takes_work: true }));
  const panel: WorkerPanel = {
    row: start,
    figures: [
      { at: "2026-12-14T09:00:00Z", slots_busy: 0, load: 0.5, memory_free_mb: 8000, disk_free_mb: 90000, usage: 0.1, round_trip_ms: 4 },
      { at: "2026-12-14T09:30:00Z", slots_busy: 1, load: 1.5, memory_free_mb: 6000, disk_free_mb: 89000, usage: 0.2, round_trip_ms: 6 },
    ],
    timings: {
      machine: "box",
      tickets: [
        {
          run: 4,
          ticket: "DEV-7",
          repo: "acme/a",
          machine: "box",
          done: false,
          seconds: 150,
          steps: [
            { step: "start", started_at: "2026-12-14T09:30:00Z", ended_at: "2026-12-14T09:30:30Z", seconds: 30, outcome: "next" },
            { step: "stack", started_at: "2026-12-14T09:30:30Z", seconds: 120, outcome: "" },
          ],
        },
      ],
      speed: [{ repo: "acme/a", tickets: 2, minutes: 12, conductor_tickets: 3, conductor_minutes: 18, says: "acme/a: 12 min a ticket on box over 2, 18 min on the conductor over 3: 1.5x as fast as the conductor" }],
    },
  };
  const client = fakeClient({
    workerBoard: vi.fn(async () => [row]),
    changeWorker,
    pauseWorker,
    drainWorker,
    resumeWorker,
    removeImpact: vi.fn(async () => ({ name: "box", tickets: row.building, says: "box stops building DEV-7; it comes back to the conductor." })),
    workerPanel: vi.fn(async () => panel),
  });
  return { client, changeWorker, pauseWorker, drainWorker, resumeWorker, set: (r: WorkerRow) => (row = r) };
}

async function rowIn(client: ReturnType<typeof fakeClient>, every = 60_000) {
  render(<RemoteResources client={client} every={every} />);
  return screen.findByRole("listitem", { name: "Machine box" });
}

describe("remote resources rows", () => {
  it("shows the step timings of tickets built on the conductor beside the machines", async () => {
    const user = userEvent.setup();
    const workerTimings = vi.fn(async () => ({
      machine: "conductor",
      speed: [],
      tickets: [
        {
          run: 2,
          ticket: "DEV-1",
          repo: "acme/a",
          machine: "conductor",
          done: true,
          seconds: 90,
          steps: [{ step: "build", started_at: "2026-12-14T09:00:00Z", ended_at: "2026-12-14T09:01:30Z", seconds: 90, outcome: "done" }],
        },
      ],
    }));
    render(<RemoteResources client={fakeClient({ workerTimings })} every={60_000} />);
    await user.click(await screen.findByText("Step timings of tickets built on this machine (the conductor)"));
    expect(screen.getByRole("table", { name: "Step timings on the conductor" })).toHaveTextContent("DEV-1--1 min 30 s");
    expect(workerTimings).toHaveBeenCalledWith("conductor");
  });

  it("shows owner, state, the live dot, servers, slots in use, what it builds, last seen and why it gets work", async () => {
    const f = fleet();
    const row = await rowIn(f.client);
    expect(row).toHaveTextContent("box");
    expect(row).toHaveTextContent("(ann)");
    expect(within(row).getByTestId("state-box")).toHaveTextContent("online");
    expect(within(row).getByRole("img", { name: "online now" })).toBeInTheDocument();
    expect(within(row).getByTestId("serves-box")).toHaveTextContent("main");
    expect(within(row).getByTestId("slots-box")).toHaveTextContent("1 of 2 slots in use");
    expect(row).toHaveTextContent("Builds: DEV-7");
    expect(row).toHaveTextContent("last seen");
    expect(within(row).getByTestId("work-box")).toHaveTextContent("Getting work: takes work: 1 of 2 slots free");
  });

  it("follows the machines live", async () => {
    const f = fleet();
    const row = await rowIn(f.client, 20);
    f.set(box({ state: "offline", online: false, takes_work: false, work: "offline: it has not checked in" }));
    expect(await within(row).findByRole("img", { name: "not online" })).toBeInTheDocument();
    expect(within(row).getByTestId("work-box")).toHaveTextContent("Not getting work: offline");
  });

  it("saves a server switch at once, confirms it and undoes it", async () => {
    const user = userEvent.setup();
    const f = fleet();
    const row = await rowIn(f.client);
    const team = within(row).getByRole("switch", { name: "team" });
    expect(team).toHaveAttribute("title", "Turn on server team for box");
    await user.click(team);
    expect(f.changeWorker).toHaveBeenLastCalledWith("box", { servers: ["main", "team"] });
    const status = await within(row).findByRole("status", { name: "Last change to box" });
    expect(status).toHaveTextContent("Saved: box now serves team.");
    await user.click(within(status).getByRole("button", { name: "Undo" }));
    expect(f.changeWorker).toHaveBeenLastCalledWith("box", { servers: ["main"] });
    expect(status).toHaveTextContent("Undone: box now serves team.");
  });

  it("steps slots within what it offered, and chips its repos", async () => {
    const user = userEvent.setup();
    const f = fleet();
    const row = await rowIn(f.client);
    await user.click(within(row).getByRole("button", { name: "One slot more for box" }));
    expect(f.changeWorker).toHaveBeenLastCalledWith("box", { slots: 3 });
    expect(await within(row).findByRole("button", { name: "One slot more for box" })).toBeDisabled();
    expect(within(row).getByRole("status", { name: "Last change to box" })).toHaveTextContent("box may build 3 tickets at once");
    await user.click(within(row).getByRole("button", { name: "One slot fewer for box" }));
    expect(f.changeWorker).toHaveBeenLastCalledWith("box", { slots: 2 });
    const b = within(row).getByRole("button", { name: "acme/b" });
    expect(b).toHaveAttribute("aria-pressed", "false");
    await user.click(b);
    expect(f.changeWorker).toHaveBeenLastCalledWith("box", { repos: ["acme/a", "acme/b"] });
  });

  it("sets its hours as a range, and says what to do when the server refuses them", async () => {
    const user = userEvent.setup();
    const f = fleet(box({ hours_offered: "Mon-Fri 09:00-18:00", hours_allowed: "Mon-Fri 09:00-18:00" }));
    const row = await rowIn(f.client);
    const from = within(row).getByLabelText("box builds from");
    await user.clear(from);
    await user.type(from, "10:00");
    await user.tab();
    expect(f.changeWorker).toHaveBeenLastCalledWith("box", { hours: "Mon-Fri 10:00-18:00" });
    // Each blur saves at once and disables the row's inputs until the save
    // ends, so each edit waits for the last save before typing.
    const until = within(row).getByLabelText("box builds until");
    await waitFor(() => expect(until).toBeEnabled());
    await user.clear(until);
    await user.type(until, "23:00");
    await user.tab();
    expect(f.changeWorker).toHaveBeenLastCalledWith("box", { hours: "Mon-Fri 10:00-23:00" });
    const fromAgain = within(row).getByLabelText("box builds from");
    await waitFor(() => expect(fromAgain).toBeEnabled());
    await user.clear(fromAgain);
    await user.type(fromAgain, "22:00");
    await user.tab();
    expect(await within(row).findByRole("alert")).toHaveTextContent('outside the "Mon-Fri 09:00-18:00" it offered. Nothing was changed: correct it and try again.');
  });

  it("saves nothing when the keyboard only passes through its hours", async () => {
    const user = userEvent.setup();
    const f = fleet();
    const row = await rowIn(f.client);
    within(row).getByLabelText("box builds from").focus();
    await user.tab();
    await user.tab();
    expect(f.changeWorker).not.toHaveBeenCalled();
    expect(within(row).queryByRole("status", { name: "Last change to box" })).not.toBeInTheDocument();
  });

  it("pauses, drains and resumes in one click, and Remove says what it affects first", async () => {
    const user = userEvent.setup();
    const f = fleet();
    const row = await rowIn(f.client);
    expect(within(row).getByRole("button", { name: "Drain" })).toHaveAttribute("title", "Drain box: it finishes the tickets it builds, takes no new ones, then pauses");
    await user.click(within(row).getByRole("button", { name: "Drain" }));
    expect(f.drainWorker).toHaveBeenCalledWith("box");
    expect(await within(row).findByTestId("state-box")).toHaveTextContent("draining");
    await user.click(within(row).getByRole("button", { name: "Resume" }));
    expect(f.resumeWorker).toHaveBeenCalledWith("box");
    await user.click(await within(row).findByRole("button", { name: "Pause" }));
    expect(f.pauseWorker).toHaveBeenCalledWith("box");
    expect(await within(row).findByText(/paused: it takes no work/)).toBeInTheDocument();
    await user.click(within(row).getByRole("button", { name: "Resume" }));
    await user.click(await within(row).findByRole("button", { name: "Remove" }));
    const ask = await within(row).findByRole("group", { name: "Remove box?" });
    expect(ask).toHaveTextContent("box stops building DEV-7");
    await user.click(within(ask).getByRole("button", { name: "Keep it" }));
    expect(within(row).queryByRole("group", { name: "Remove box?" })).not.toBeInTheDocument();
  });

  it("offers only Resume and Remove on a draining machine, as the server pauses only a working one", async () => {
    const f = fleet(box({ state: "draining", takes_work: false, work: "draining: it finishes the ticket it holds, then pauses" }));
    const row = await rowIn(f.client);
    const actions = within(row).getByRole("group", { name: "Actions for box" });
    expect(within(actions).getByRole("button", { name: "Resume" })).toBeInTheDocument();
    expect(within(actions).getByRole("button", { name: "Remove" })).toBeInTheDocument();
    expect(within(actions).queryByRole("button", { name: "Pause" })).not.toBeInTheDocument();
    expect(within(actions).queryByRole("button", { name: "Drain" })).not.toBeInTheDocument();
  });

  it("opens its panel in place: live tickets opening in place, charts, history and speed", async () => {
    const user = userEvent.setup();
    const f = fleet();
    const row = await rowIn(f.client);
    await user.click(within(row).getByRole("button", { name: "Open panel" }));
    const panel = await within(row).findByRole("region", { name: "Panel: box" });
    const ticket = await within(panel).findByRole("button", { name: "DEV-7" });
    await user.click(ticket);
    const open = within(panel).getByRole("region", { name: "Ticket DEV-7" });
    expect(within(open).getByRole("table", { name: "Steps of DEV-7" })).toHaveTextContent("Stack up2 min 0 s so far");
    expect(within(panel).getByRole("img", { name: /Slots in use over the last day: 1 now, peak 1/ })).toBeInTheDocument();
    expect(within(panel).getByRole("img", { name: /Free memory over the last day: 6000 MB now/ })).toBeInTheDocument();
    expect(within(panel).getByRole("list", { name: "History of box" })).toHaveTextContent("approved by ann");
    expect(within(panel).getByRole("list", { name: "Speed per repo" })).toHaveTextContent("1.5x as fast as the conductor");
    expect(within(panel).getByRole("table", { name: "Step timings on box" })).toHaveTextContent("DEV-7");
  });
});
