import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { ApiClient } from "@/api/client";
import type { Report, Ticket } from "@/api/types";
import type { Work } from "@/api/work";
import { useRoute } from "@/routes";
import { TicketPanelHost } from "@/shell/TicketPanel";
import type { Subscribe } from "@/shell/useShell";
import { fakeClient } from "@/test/client";
import { WorkPage, workPoll } from "./WorkPage";

const noEvents: Subscribe = () => () => undefined;

const line = (text: string) => ({ who: "afm", text });

// twoServers is Work as afm serve joins it: this server, "main", and team,
// with a third that does not answer.
const twoServers: Work = {
  servers: [
    {
      name: "main",
      gauges: {
        building: 1,
        builders: 3,
        held_apart: 1,
        holds: [{ run: 2, ticket: "DEV-4", why: "waits for its blocker DEV-3" }],
        usage: 0.38,
        usage_max: 0.9,
        memory_free_bytes: 6e9,
        memory_total_bytes: 16e9,
        builder_memory_bytes: 2e9,
        disk_free_bytes: 40e9,
      },
    },
    { name: "team", gauges: { building: 2, builders: 2, held_apart: 0, holds: [], memory_free_bytes: 0, memory_total_bytes: 0, disk_free_bytes: 0 } },
    { name: "gone", error: "no afm API answered", gauges: { building: 0, builders: 0, held_apart: 0, holds: [], memory_free_bytes: 0, memory_total_bytes: 0, disk_free_bytes: 0 } },
  ],
  runs: [
    { server: "main", id: 2, epic: "E-1", state: "running", started_at: "2026-12-12T08:00:00Z", tickets: 2, merged: 0, building: 1 },
    { server: "team", id: 7, epic: "E-9", state: "running", started_at: "2026-12-12T08:00:00Z", tickets: 1, merged: 0, building: 1 },
  ],
  tickets: [
    {
      server: "main", run: 2, epic: "E-1", key: "DEV-3", stage: "building", total_seconds: 4200,
      steps: [{ step: "plan", seconds: 600 }, { step: "build", seconds: 3600 }], slowest: "build",
      machine: "ann-mbp", placed_why: "ann-mbp builds it: its repo is already cloned, 3 free slots", pin: "ann-mbp",
    },
    {
      server: "main", run: 2, epic: "E-1", key: "DEV-4", stage: "queued", waits: "plan", why: "waits for its blocker DEV-3", total_seconds: 600,
      steps: [{ step: "plan", seconds: 600 }], slowest: "plan", first: true,
    },
    {
      server: "team", run: 7, epic: "E-9", key: "DEV-3", stage: "review", waits: "ci", why: "CI runs on its head", total_seconds: 7200,
      steps: [{ step: "plan", seconds: 60 }, { step: "build", seconds: 1200 }, { step: "ci", seconds: 5940 }], slowest: "ci",
    },
  ],
  agents: [
    { server: "main", run: 2, ticket: "DEV-3", agent: "builder-DEV-3", role: "builder", doing: "builder started" },
    { server: "team", run: 7, agent: "architect", role: "architect", doing: "working" },
  ],
  activity: [
    { server: "team", run: 7, ticket: "DEV-3", agent: "afm", text: "pull request opened", at: "2026-12-12T09:05:00Z" },
    { server: "main", run: 2, ticket: "DEV-3", agent: "builder", text: "builder started", at: "2026-12-12T09:00:00Z" },
  ],
  epics: [
    { server: "main", epic: "E-1", name: "Payments", stage: "building", done: 1, total: 4, now: line("builder on DEV-3"), next: line("DEV-4 builds"), runs: [2] },
    { server: "team", epic: "E-9", stage: "building", done: 0, total: 1, now: line("CI on DEV-3"), next: line("merge"), runs: [7] },
  ],
};

const teamTicket: Ticket = {
  run_id: 7, key: "DEV-3", state: "review", branch: "afm/dev-3", pr: 12, attempts: 1,
  started_at: "2026-12-12T08:00:00Z", pr_opened_at: "2026-12-12T09:05:00Z", updated_at: "2026-12-12T09:05:00Z", check: "", job: 0,
} as Ticket;

// Routed is Work as the app shows it: read from the address, with the
// ticket panel the address can open.
function Routed({ client }: { client: ApiClient }) {
  const route = useRoute();
  return (
    <TicketPanelHost client={client} events={noEvents} route={route}>
      <WorkPage client={client} events={noEvents} route={route} />
    </TicketPanelHost>
  );
}

// teamRun is run 7 on team as its report says it.
const teamRun = { id: 7, epic: "E-9", state: "stopped", repo: "acme/team", base: "main", started_by: "sam", continuable: true };

function setup(over: Partial<ApiClient> = {}, hash = "#/work", teamOver: Partial<ApiClient> = {}) {
  window.location.hash = hash;
  const stopRun = vi.fn(async (run: number | "latest") => ({ id: Number(run), state: "stopped" }) as never);
  const continueRun = vi.fn(async (run: number) => ({ id: run, epic: "E-9", state: "running" }));
  const team = fakeClient({
    ticket: async () => teamTicket,
    runStatus: async () => ({ run: { id: 7, epic: "E-9", state: "running" }, tickets: [teamTicket], text: "" }) as never,
    report: async () => ({ performance: { tickets: [], concurrency: {}, resources: {}, stalls: [] } }) as unknown as Report,
    stopRun,
    continueRun,
    ...teamOver,
  });
  const on = vi.fn((server: string) => (server === "team" ? team : main));
  const main: ApiClient = fakeClient({ work: async () => twoServers, on, ...over });
  const user = userEvent.setup();
  render(<Routed client={main} />);
  return { user, on, stopRun, continueRun, team, main };
}

describe("WorkPage", () => {
  it("shows each server's gauges, a down server's error among them", async () => {
    setup();
    const main = await screen.findByRole("group", { name: "Gauges of main" });
    expect(main).toHaveTextContent("1 of 3 builders");
    expect(main).toHaveTextContent("1 by the plan");
    expect(main).toHaveTextContent("DEV-4: waits for its blocker DEV-3");
    expect(main).toHaveTextContent("38% of the week, new tickets stop at 90%");
    expect(main).toHaveTextContent("6.0 GB of 16.0 GB, room for 3 more builders");
    expect(main).toHaveTextContent("40.0 GB");
    expect(screen.getByRole("group", { name: "Gauges of team" })).toHaveTextContent("2 of 2 builders");
    expect(within(screen.getByRole("group", { name: "Gauges of gone" })).getByRole("alert")).toHaveTextContent("no afm API answered");
  });

  it("lists tickets from both servers with stage, wait and total, and shows a ticket's steps with the slowest marked", async () => {
    const { user } = setup();
    const team = await screen.findByRole("row", { name: "DEV-3 on team, run 7" });
    expect(team).toHaveTextContent("review");
    expect(team).toHaveTextContent("CI");
    expect(team).toHaveTextContent("CI runs on its head");
    expect(team).toHaveTextContent("2h");
    const held = screen.getByRole("row", { name: "DEV-4 on main, run 2" });
    expect(held).toHaveTextContent("the plan");
    expect(held).toHaveTextContent("waits for its blocker DEV-3");
    await user.click(within(team).getByRole("button", { name: "DEV-3" }));
    const steps = screen.getByRole("list", { name: "Steps of DEV-3" });
    const items = within(steps).getAllByRole("listitem");
    expect(items.map((i) => i.textContent)).toEqual(["Plan 1m", "Build 20m", "CI 1h 39m · slowest"]);
    expect(items[2]).toHaveAttribute("data-slowest", "true");
  });

  it("says where each ticket builds and why", async () => {
    setup();
    const placed = await screen.findByRole("row", { name: "DEV-3 on main, run 2" });
    expect(placed).toHaveTextContent("Builds on ann-mbp: ann-mbp builds it: its repo is already cloned, 3 free slots");
    expect(screen.getByRole("row", { name: "DEV-4 on main, run 2" })).not.toHaveTextContent("Builds on");
  });

  it("marks the tickets an operator put first", async () => {
    setup();
    const first = await screen.findByRole("row", { name: "DEV-4 on main, run 2" });
    expect(within(first).getByLabelText("First: takes the next free builder ahead of the rest of its run")).toHaveTextContent("first");
    expect(screen.getByRole("row", { name: "DEV-3 on main, run 2" })).not.toHaveTextContent("first");
  });

  it("marks the tickets a person pinned to a machine, naming it", async () => {
    setup();
    const pinned = await screen.findByRole("row", { name: "DEV-3 on main, run 2" });
    expect(within(pinned).getByLabelText("Pinned to ann-mbp: every turn of it builds there")).toHaveTextContent("pinned: ann-mbp");
    expect(screen.getByRole("row", { name: "DEV-4 on main, run 2" })).not.toHaveTextContent("pinned");
  });

  it("opens a ticket of another server in the side panel, read from that server", async () => {
    const { user, on } = setup();
    await user.click(await screen.findByRole("button", { name: "Open DEV-3 on team, run 7 in the side panel" }));
    const panel = await screen.findByRole("dialog", { name: "Ticket DEV-3" });
    expect(on).toHaveBeenCalledWith("team");
    expect(panel).toHaveTextContent("DEV-3 on team, run 7");
    for (const tab of ["Timeline", "Agents", "CI", "Findings"]) {
      expect(await within(panel).findByRole("tab", { name: tab })).toBeInTheDocument();
    }
  });

  it("feature 27: shows a team ticket's decision in the panel, and resumes and sends back on team", async () => {
    const held = { ...teamTicket, key: "DEV-3", state: "held", pr: 0, waits_for: "waiting for a person: which parser?" } as Ticket;
    const decision = {
      id: 1, run_id: 7, asker: "architect", kind: "operator", question: "Which parser should DEV-3 use?", tickets: ["DEV-3"], hold: ["DEV-3"],
      options: ["The old one", "The new one"], recommended: 1, reason: "it is smaller", state: "open", filed: "2026-12-12T09:00:00Z", applied: [],
    };
    const resume = vi.fn(async () => ({ ticket: "DEV-3", state: "queued" }) as never);
    const rework = vi.fn(async () => ({ ticket: "DEV-3", pr: 12, round: 1, rounds: 3 }) as never);
    let ticket = held;
    const team = fakeClient({
      ticket: async () => ticket,
      runStatus: async () => ({ run: { id: 7, epic: "E-9", state: "running" }, tickets: [ticket], text: "" }) as never,
      ticketDecisions: async () => [decision] as never,
      resume,
      rework,
    });
    const main: ApiClient = fakeClient({ work: async () => twoServers, on: (s) => (s === "team" ? team : main) });
    const user = userEvent.setup();
    const { unmount } = render(
      <TicketPanelHost client={main} events={noEvents}>
        <WorkPage client={main} events={noEvents} />
      </TicketPanelHost>,
    );
    await user.click(await screen.findByRole("button", { name: "Open DEV-3 on team, run 7 in the side panel" }));
    let panel = await screen.findByRole("dialog", { name: "Ticket DEV-3" });
    expect(await within(panel).findByRole("heading", { name: "Waits for a decision" })).toBeInTheDocument();
    expect(panel).toHaveTextContent("Which parser should DEV-3 use?");
    await user.click(within(panel).getByRole("button", { name: /^Resume with a note/ }));
    await user.type(within(panel).getByLabelText("Note for the builder"), "use the new one");
    await user.click(within(panel).getByRole("button", { name: "Resume" }));
    await user.click(within(panel).getByRole("button", { name: "Resume anyway" }));
    expect(resume).toHaveBeenCalledWith("DEV-3", 7, { note: "use the new one", confirm: true });
    unmount();

    ticket = { ...teamTicket, state: "review", pr: 12 } as Ticket;
    render(
      <TicketPanelHost client={main} events={noEvents}>
        <WorkPage client={main} events={noEvents} />
      </TicketPanelHost>,
    );
    await user.click(await screen.findByRole("button", { name: "Open DEV-3 on team, run 7 in the side panel" }));
    panel = await screen.findByRole("dialog", { name: "Ticket DEV-3" });
    await user.click(await within(panel).findByRole("button", { name: "Send back to builder" }));
    await user.type(within(panel).getByLabelText("Note for the builder"), "add a test");
    await user.click(within(panel).getByRole("button", { name: "Send back" }));
    expect(rework).toHaveBeenCalledWith("DEV-3", 7, { note: "add a test" });
    expect(await within(panel).findByRole("status")).toHaveTextContent("Sent back");
  });

  it("feature 24: shows agents now and one activity feed newest first, and the epics' cards", async () => {
    setup();
    const agents = await screen.findByRole("region", { name: "Agents now" });
    expect(agents).toHaveTextContent("builder on DEV-3");
    expect(agents).toHaveTextContent("builder started");
    expect(agents).toHaveTextContent("architect");
    const feed = within(screen.getByRole("region", { name: "Activity" })).getAllByRole("listitem");
    expect(feed[0]).toHaveTextContent("pull request opened");
    expect(feed[1]).toHaveTextContent("builder started");
    const epic = screen.getByRole("article", { name: "Epic E-1 on main" });
    expect(epic).toHaveTextContent("Payments");
    expect(epic).toHaveTextContent("1 of 4 done");
    expect(epic).toHaveTextContent("Now: builder on DEV-3");
    expect(epic).toHaveTextContent("Next: DEV-4 builds");
  });

  it("feature 21: filters to one run by its address, shows its performance and stops it on the server that holds it", async () => {
    const { user, stopRun } = setup();
    await user.selectOptions(await screen.findByRole("combobox", { name: "Run" }), "team/7");
    await vi.waitFor(() => expect(window.location.hash).toBe("#/work?run=7&server=team"));
    await vi.waitFor(() => expect(screen.queryByRole("row", { name: "DEV-4 on main, run 2" })).not.toBeInTheDocument());
    expect(screen.getByRole("row", { name: "DEV-3 on team, run 7" })).toBeInTheDocument();
    expect(await screen.findByRole("heading", { name: /Performance/ })).toBeInTheDocument();
    await user.click(within(screen.getByRole("region", { name: "Run 7 on team" })).getByRole("button", { name: "Stop run" }));
    expect(stopRun).toHaveBeenCalledWith(7);
  });

  it("feature 21: an old run address lands on Work filtered by that run, with its menu, and Continue for a stopped one", async () => {
    const report = async () => ({ run: teamRun, tickets: [], lines: [], usage: [], total_usage: { turns: 0, input_tokens: 0, cache_write_tokens: 0, cache_read_tokens: 0, output_tokens: 0, cost_usd: 0 } }) as unknown as Report;
    const { user, continueRun } = setup({}, "#/work?run=7&server=team", { report });
    const header = await screen.findByRole("region", { name: "Run 7 on team" });
    expect(await within(header).findByText(/acme\/team · base main · started by sam/)).toBeInTheDocument();
    const menu = within(header).getByRole("navigation", { name: "Run 7 menu" });
    expect(within(menu).getByRole("link", { name: "Plan" })).toHaveAttribute("href", "#/needs?plan=7&server=team");
    expect(within(menu).getByRole("link", { name: "Decisions" })).toHaveAttribute("href", "#/work?run=7&server=team&view=decisions");
    expect(within(menu).getByRole("link", { name: "Resources, peaks and averages" })).toHaveAttribute("href", "#/work?run=7&server=team&view=resources");
    expect(within(menu).getByRole("link", { name: "Morning report" })).toHaveAttribute("href", "#/setup?section=reports&run=7&server=team");
    expect(within(menu).getByRole("link", { name: "Logs" })).toHaveAttribute("href", "#/setup?section=logs&run=7&server=team");
    await user.click(within(menu).getByRole("button", { name: "Continue" }));
    expect(continueRun).toHaveBeenCalledWith(7);
  });

  it("feature 22: shows the picked run's totals beside its performance", async () => {
    const report = async () => ({ run: teamRun, tickets: [], lines: [], usage: [], total_usage: { turns: 0, input_tokens: 0, cache_write_tokens: 0, cache_read_tokens: 0, output_tokens: 0, cost_usd: 0 } }) as unknown as Report;
    setup({}, "#/work?run=7&server=team", { report });
    const totals = await screen.findByRole("region", { name: "Run totals" });
    expect(totals).toHaveTextContent("Median time to PR");
    expect(totals).toHaveTextContent("CI fix rounds");
  });

  it("feature 23: filters the board by state, with tickets under way before those that ended", async () => {
    const merged = { server: "main", run: 2, epic: "E-1", key: "DEV-1", stage: "merged", total_seconds: 60, steps: [] };
    const { user } = setup({ work: async () => ({ ...twoServers, tickets: [merged, ...twoServers.tickets] }) });
    const board = await screen.findByRole("region", { name: "Tickets" });
    const rows = () => within(board).getAllByRole("row").slice(1).map((r) => r.getAttribute("aria-label"));
    expect(rows()[rows().length - 1]).toBe("DEV-1 on main, run 2");
    const filter = within(board).getByRole("group", { name: "Filter tickets by state" });
    await user.click(within(filter).getByRole("button", { name: "queued" }));
    expect(rows()).toEqual(["DEV-4 on main, run 2"]);
    await user.click(within(filter).getByRole("button", { name: "All" }));
    expect(rows()).toHaveLength(4);
  });

  it("features 1 and 16: an epic's card says its PRD and how following it goes, and opens the epic beside the board", async () => {
    const home = async () => ({
      epics: [{ epic: "E-1", name: "Payments", path: "docs/pay.md", latest: "1.4", stage: "building", followed: true, read_at: "2026-12-12T08:00:00Z", runs: [2], usage: 0, usage_known: false, needs_me: { count: 0, items: [] }, open: 0, waiting: 0, created: 4, built: 1 }],
      week: { weekly: 0 },
    });
    const teamHome = async () => ({
      epics: [{ epic: "E-9", name: "", path: "docs/team.md", stage: "building", followed: true, stop_reason: "the file is gone", runs: [7], usage: 0, usage_known: false, needs_me: { count: 0, items: [] }, open: 0, waiting: 0, created: 1, built: 0 }],
      week: { weekly: 0 },
    });
    setup({ home: home as ApiClient["home"] }, "#/work", { home: teamHome as ApiClient["home"] });
    const card = await screen.findByRole("article", { name: "Epic E-1 on main" });
    expect(await within(card).findByText(/PRD docs\/pay\.md/)).toBeInTheDocument();
    expect(card).toHaveTextContent("Following its PRD, last read");
    expect(within(card).getByRole("link", { name: /^Open E-1/ })).toHaveAttribute("href", "#/work?epic=E-1&server=main");
    const team = screen.getByRole("article", { name: "Epic E-9 on team" });
    expect(await within(team).findByText("Following stopped: the file is gone")).toBeInTheDocument();
  });

  it("features 8, 13 and 18: an epic opens beside the board with its build, versions and runs with their decisions", async () => {
    const epic = vi.fn(async () => Promise.reject(new Error("E-1: read in this test")));
    const runs = async () => [{ run: { id: 2, epic: "E-1", state: "running" }, tickets: 2, merged: 0 }];
    setup({ epic, runs }, "#/work?epic=E-1");
    const panel = await screen.findByRole("dialog", { name: "Epic E-1" });
    await vi.waitFor(() => expect(epic).toHaveBeenCalledWith("E-1"));
    const list = await within(panel).findByRole("list", { name: "Runs of E-1" });
    expect(within(list).getByRole("link", { name: "Its decisions" })).toHaveAttribute("href", "#/work?run=2&view=decisions");
  });

  it("feature 7: a run's architect decisions open beside Work", async () => {
    const decisions = vi.fn(async () => [{ id: 1, kind: "plan", question: "Who owns invoice-api?", answer: "DEV-50", reason: "it lands first", tickets: ["DEV-50"], at: "" }]);
    setup({ decisions: decisions as ApiClient["decisions"] }, "#/work?run=2&view=decisions");
    const panel = await screen.findByRole("dialog", { name: "Decisions of run 2" });
    expect(await within(panel).findByText("Who owns invoice-api?")).toBeInTheDocument();
    expect(decisions).toHaveBeenCalledWith(2);
  });

  it("feature 25: a ticket's address opens its side panel over Work, and closing it leaves the address", async () => {
    const { user } = setup({}, "#/work?ticket=DEV-3&run=7&server=team");
    const panel = await screen.findByRole("dialog", { name: "Ticket DEV-3" });
    expect(panel).toHaveTextContent("DEV-3 on team, run 7");
    await user.click(within(panel).getByRole("button", { name: "Close the ticket" }));
    await vi.waitFor(() => expect(window.location.hash).toBe("#/work?run=7&server=team"));
  });

  it("says when Work cannot be read", async () => {
    setup({ work: async () => Promise.reject(new Error("the server is down")) });
    expect(await screen.findByRole("alert")).toHaveTextContent("Work could not be read: the server is down");
  });

  it("waits for a slow answer before reading Work again, rather than stacking reads", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      let answer: (w: Work) => void = () => undefined;
      const work = vi.fn(() => new Promise<Work>((resolve) => (answer = resolve)));
      render(<WorkPage client={fakeClient({ work })} events={noEvents} />);
      await act(async () => {
        await vi.advanceTimersByTimeAsync(6 * workPoll);
      });
      expect(work).toHaveBeenCalledTimes(1);
      await act(async () => {
        answer(twoServers);
        await vi.advanceTimersByTimeAsync(6 * workPoll - 100);
      });
      expect(work).toHaveBeenCalledTimes(1);
      await act(async () => {
        await vi.advanceTimersByTimeAsync(200);
      });
      expect(work).toHaveBeenCalledTimes(2);
    } finally {
      vi.useRealTimers();
    }
  });
});
