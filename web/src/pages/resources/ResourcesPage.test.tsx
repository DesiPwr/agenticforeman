import { act, render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ApiError, type ApiClient } from "@/api/client";
import type { AfmEvent, RunResources, Sample, Status } from "@/api/types";
import type { EventOptions } from "@/api/events";
import { ResourcesPage } from "./ResourcesPage";

const gib = 2 ** 30;

function sample(): Sample {
  return {
    run_id: 4,
    at: "2026-11-28T10:00:00Z",
    machine: { cpus: 8, memory_total_bytes: 16 * gib, cpu_percent: 300, memory_bytes: 6 * gib },
    // Out of order on purpose: the page sorts.
    agents: [
      { agent: "qa-T-12", role: "qa", ticket: "T-12", pgid: 2, cpu_percent: 20, memory_bytes: 0.5 * gib },
      { agent: "builder-T-14", role: "builder", ticket: "T-14", pgid: 3, cpu_percent: 80, memory_bytes: 1.2 * gib },
    ],
    tickets: [
      { ticket: "T-12", project: "afm-t-12", agents: { cpu_percent: 20, memory_bytes: 0.5 * gib }, stack: { cpu_percent: 5, memory_bytes: 0.3 * gib }, cpu_percent: 25, memory_bytes: 0.8 * gib },
      { ticket: "T-14", project: "afm-t-14", agents: { cpu_percent: 80, memory_bytes: 1.2 * gib }, stack: { cpu_percent: 40, memory_bytes: 0.8 * gib }, cpu_percent: 120, memory_bytes: 2 * gib, stack_health: "healthy" },
    ],
    plan: {
      current: 0.78,
      weekly: 0.78,
      windows: [
        { name: "seven_day", model: "all models", used: 0.78, resets_at: "2999-01-01T00:00:00Z" },
        { name: "five_hour", model: "all models", used: null, resets_at: "2026-11-28T09:00:00Z" },
      ],
    },
  };
}

const status: Status = { run: { id: 4, epic: "T-41 Search", state: "running", usage_max: 0.8, weekly_cap: 0.95 }, tickets: [], text: "" };
const peaks: RunResources = {
  run_id: 4,
  samples: 12,
  tickets: [{ ticket: "T-14", samples: 10, peak_cpu_percent: 150, avg_cpu_percent: 90, peak_memory_bytes: 2.5 * gib, avg_memory_bytes: 1.5 * gib }],
};

function fakeClient(over: Partial<ApiClient> = {}): ApiClient {
  const no = async () => Promise.reject(new Error("not used"));
  return {
    server: no,
    setup: no,
    runs: no,
    runStatus: async () => status,
    report: no,
    inbox: async () => [],
    resources: async () => sample(),
    projects: no,
    project: no,
    createProject: no,
    updateProject: no,
    projectSettings: no,
    setProjectSettings: no,
    projectHistory: no,
    readyTickets: no,
    startRun: no,
    makePlan: no,
    stopRun: no,
    continueRun: no,
    ticket: no,
    ticketTracker: no,
    ticketAgents: no,
    agentOutput: no,
    runResources: async () => peaks,
    say: no,
    runPlan: no,
    approvePlan: no,
    rejectPlan: no,
    dismissPlan: no,
    movePlanTicket: no,
    decisions: no,
    openDecisions: no,
    decision: no,
    ticketDecisions: no,
    answerDecision: no,
    askDecision: no,
    merge: no,
    resume: no,
    rework: no,
    dismissInbox: no,
    runLog: no,
    tryStack: no,
    intakes: no,
    intakeClauses: no,
    startIntake: no,
    intakeStatus: no,
    intakeLedger: no,
    intakeDrafts: no,
    intakeDelta: no,
    draftIntake: no,
    editDraft: no,
    dropDraft: no,
    approveDraft: no,
    approveIntake: no,
    follow: no,
    following: no,
    startEpic: no,
    epics: no,
    epic: no,
    refreshEpic: no,
    approveEpic: no,
    setEpicSettings: no,
    restartEpic: no,
    buildEpic: no,
    approveEpicChange: no,
    dismissEpicChange: no,
    dismissEpicChanges: no,
    epicMerges: no,
    mergeEpicPR: no,
    mergeEpicReady: no,
    home: no,
    feed: no,
    feedAct: no,
    feedUndo: no,
    switches: no,
    setSwitch: no,
    connections: no,
    inspectRepo: no,
    capacity: no,
    workerResources: no,
    workerHistory: no,
    joinLink: no,
    makeJoinLink: no,
    turnOffJoinLink: no,
    setJoinLinkHours: no,
    workers: no,
    worker: no,
    approveWorker: no,
    declineWorker: no,
    changeWorker: no,
    removeWorker: no,
    workerLinks: no,
    workerPresence: no,
    workerBoard: no,
    workerPanel: no,
    pauseWorker: no,
    drainWorker: no,
    resumeWorker: no,
    removeImpact: no,
    workerTimings: no,
    work: no,
    on: () => fakeClient(over),
    ...over,
  };
}

function stream() {
  const subs: EventOptions[] = [];
  return {
    subscribe: (o: EventOptions) => {
      subs.push(o);
      return () => subs.splice(subs.indexOf(o), 1);
    },
    push(e: Partial<AfmEvent>) {
      const ev: AfmEvent = { id: 1, run_id: 4, kind: "resources_sampled", subject: "run", body: "", at: "", ...e };
      for (const s of subs) s.onEvent(ev);
    },
    subs,
  };
}

const rowsOf = (name: string) => within(screen.getByRole("table", { name })).getAllByRole("row").slice(1);

describe("ResourcesPage", () => {
  it("shows the machine, then agents and ticket stacks, heaviest first", async () => {
    render(<ResourcesPage client={fakeClient()} subscribe={stream().subscribe} />);
    const machine = await screen.findByRole("region", { name: "Machine" });
    expect(machine).toHaveTextContent("CPU3 CPUs of 8");
    expect(machine).toHaveTextContent("Memory6.0 GB of 16.0 GB");
    expect(within(machine).getAllByRole("progressbar").map((p) => p.getAttribute("aria-valuenow"))).toEqual(["38", "38"]);

    expect(rowsOf("Agents").map((r) => r.textContent)).toEqual([
      expect.stringMatching(/^builder-T-14Builder.*T-14.*0.8 CPUs.*1.2 GB/),
      expect.stringMatching(/^qa-T-12QA.*T-12.*0.2 CPUs.*512 MB/),
    ]);
    const tickets = rowsOf("Ticket stacks");
    expect(tickets.map((r) => within(r).getByRole("link").textContent)).toEqual(["T-14", "T-12"]);
    expect(within(first(tickets)).getByRole("link")).toHaveAttribute("href", "#/work?ticket=T-14&run=4");
    expect(first(tickets)).toHaveTextContent("2.0 GB");
    expect(first(tickets)).toHaveTextContent("healthy");
  });

  it("shows each plan window, its model, share used and reset, and the run's limits", async () => {
    render(<ResourcesPage client={fakeClient()} subscribe={stream().subscribe} />);
    const plan = await screen.findByRole("region", { name: "Plan usage" });
    const rows = within(plan).getAllByRole("listitem");
    expect(rows[0]).toHaveTextContent("7-day window");
    expect(rows[0]).toHaveTextContent("all models");
    expect(rows[0]).toHaveTextContent("78%");
    expect(rows[0]).toHaveTextContent(/resets in \d+d/);
    expect(rows[1]).toHaveTextContent("5-hour window");
    expect(rows[1]).toHaveTextContent("No figure yet");
    expect(within(rows[1] as HTMLElement).queryByRole("progressbar")).not.toBeInTheDocument();
    expect(plan).toHaveTextContent("No new ticket starts at80% plan usage");
    expect(plan).toHaveTextContent("The run stops at95% weekly usage");
  });

  it("shows the run's peaks and averages per ticket", async () => {
    render(<ResourcesPage client={fakeClient()} subscribe={stream().subscribe} run={4} />);
    expect(await screen.findByRole("heading", { level: 1, name: "Resources · run 4" })).toBeInTheDocument();
    const [row] = await screen.findAllByRole("row", { name: /T-14.*2.5 GB/ });
    expect(row).toHaveTextContent("T-141.5 CPUs0.9 CPUs2.5 GB1.5 GB10");
  });

  it("reads again on each live event", async () => {
    const resources = vi.fn(async () => sample());
    const s = stream();
    render(<ResourcesPage client={fakeClient({ resources })} subscribe={s.subscribe} run={4} />);
    await screen.findByRole("region", { name: "Machine" });
    expect(s.subs[0]?.run).toBe(4);
    const before = resources.mock.calls.length;
    const next = sample();
    next.machine = { cpus: 8, memory_total_bytes: 16 * gib, cpu_percent: 400, memory_bytes: 8 * gib };
    resources.mockResolvedValue(next);
    await act(async () => s.push({ id: 9 }));
    expect(resources.mock.calls.length).toBeGreaterThan(before);
    expect(await screen.findByText("8.0 GB")).toBeInTheDocument();
  });

  it("says when the run has no reading yet", async () => {
    const resources = async () => Promise.reject(new ApiError(404, "run 4 has no resource sample yet"));
    const runResources = async () => ({ run_id: 4, samples: 0, tickets: [] });
    render(<ResourcesPage client={fakeClient({ resources, runResources })} subscribe={stream().subscribe} />);
    expect(await screen.findByText("No reading yet. A run takes its first once it starts building.")).toBeInTheDocument();
    expect(await screen.findByText("No samples in this run yet.")).toBeInTheDocument();
  });

  // A newer server answers a run with no sample with plan usage alone.
  it("says when the run has no reading yet, from a server that sends plan usage alone", async () => {
    const resources = async () => ({ run_id: 4, plan: { current: 0.38, weekly: 0.38, windows: [], at: "2026-12-02T09:00:00Z" } });
    const runResources = async () => ({ run_id: 4, samples: 0, tickets: [] });
    render(<ResourcesPage client={fakeClient({ resources, runResources })} subscribe={stream().subscribe} />);
    expect(await screen.findByText("No reading yet. A run takes its first once it starts building.")).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Agents" })).toBeNull();
  });
});

function first<T>(xs: T[]): T {
  const [x] = xs;
  if (x === undefined) throw new Error("empty list");
  return x;
}
