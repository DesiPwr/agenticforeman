import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { App } from "./App";
import type { ApiClient } from "./api/client";
import { ApiError } from "./api/client";
import { noProjectCalls } from "./test/client";
import type { Feed, FeedItem, InboxItem, Sample } from "./api/types";

function fakeClient(over: Partial<ApiClient> = {}): ApiClient {
  const sample: Sample = {
    run_id: 4,
    at: "2026-11-28T09:00:00Z",
    plan: {
      current: 0.3,
      weekly: 0.78,
      windows: [{ name: "seven_day", model: "all models", used: 0.78, resets_at: "2026-11-29T08:00:00Z" }],
    },
  };
  const inbox: InboxItem[] = [
    { kind: "merge", subject: "DEV-1", text: "ready to merge" },
    { kind: "question", subject: "builder-1", text: "which db?" },
  ];
  return {
    server: async () => ({ name: "studio", version: "v0.1.30", ui: true }),
    setup: async () => ({ server: "", pack: "", items: [] }),
    runs: async () => [],
    report: async () => Promise.reject(new ApiError(404, "no runs yet")),
    projects: async () => [],
    startRun: async () => ({ id: 5, epic: "afm", state: "running" }),
    makePlan: async () => Promise.reject(new ApiError(404, "not found")),
    runStatus: async () => ({ run: { id: 4, epic: "afm", state: "running" }, tickets: [], text: "" }),
    inbox: async () => inbox,
    resources: async () => sample,
    stopRun: async () => ({ id: 4, epic: "afm", state: "stopping" }),
    continueRun: async () => ({ id: 4, epic: "afm", state: "running" }),
    ticket: async () => Promise.reject(new ApiError(404, "no ticket")),
    ticketTracker: async () => Promise.reject(new ApiError(404, "no ticket")),
    ticketAgents: async () => [],
    agentOutput: async (session) => ({ session, items: [], next: 0, more: false }),
    runResources: async () => ({ run_id: 4, tickets: [] }),
    say: async () => Promise.reject(new ApiError(404, "no agent")),
    runPlan: async () => Promise.reject(new ApiError(404, "no plan")),
    approvePlan: async () => Promise.reject(new ApiError(404, "no plan")),
    rejectPlan: async () => Promise.reject(new ApiError(404, "no plan")),
    dismissPlan: async () => Promise.reject(new ApiError(404, "no plan")),
    movePlanTicket: async () => Promise.reject(new ApiError(404, "no plan")),
    decisions: async () => [],
    merge: async () => Promise.reject(new ApiError(404, "no ticket")),
    resume: async () => Promise.reject(new ApiError(404, "no ticket")),
    rework: async () => Promise.reject(new ApiError(404, "no ticket")),
    dismissInbox: async () => Promise.reject(new ApiError(404, "no item")),
    runLog: async () => Promise.reject(new ApiError(404, "no run")),
    ...noProjectCalls,
    ...over,
  };
}

const noEvents = () => () => {};

describe("App shell", () => {
  it("shows the server, plan usage and inbox count in the top bar", async () => {
    render(<App client={fakeClient()} events={noEvents} />);
    const bar = screen.getByRole("banner");
    expect(await within(bar).findByText("studio")).toBeInTheDocument();
    expect(within(bar).getByText("v0.1.30")).toBeInTheDocument();
    expect(within(bar).getByRole("searchbox", { name: "Search tickets" })).toBeInTheDocument();
    const usage = within(bar).getByRole("progressbar", { name: "Plan usage, this week" });
    expect(usage).toHaveAttribute("aria-valuenow", "78");
    expect(within(bar).getByText(/^Resets /)).toBeInTheDocument();
    expect(await within(bar).findByRole("link", { name: "Waiting on you, 2 items" })).toHaveAttribute("href", "#/needs");
  });

  it("shows how old the plan usage reading is", async () => {
    const at = new Date(Date.now() - 4 * 60_000 - 5_000).toISOString();
    const resources = async (): Promise<Sample> => ({ run_id: 0, plan: { current: 0.38, weekly: 0.38, windows: [], at } });
    render(<App client={fakeClient({ resources })} events={noEvents} />);
    const bar = screen.getByRole("banner");
    expect(await within(bar).findByText("38%, 4 min ago")).toBeInTheDocument();
    const usage = within(bar).getByRole("group", { name: "Plan usage, this week" });
    expect(usage).not.toHaveAttribute("data-stale");
  });

  it("greys a plan usage reading older than 30 minutes, and says why a newer read failed", async () => {
    const at = new Date(Date.now() - 31 * 60_000).toISOString();
    const failed = "claude -p /usage: exit status 1";
    const resources = async (): Promise<Sample> => ({ run_id: 0, plan: { current: 0.38, weekly: 0.38, windows: [], at, failed } });
    render(<App client={fakeClient({ resources })} events={noEvents} />);
    const bar = screen.getByRole("banner");
    expect(await within(bar).findByText("38%, 31 min ago")).toBeInTheDocument();
    expect(within(bar).getByRole("group", { name: "Plan usage, this week" })).toHaveAttribute("data-stale", "true");
    expect(within(bar).getByText(`Latest read failed: ${failed}`)).toBeInTheDocument();
  });

  it("says plan usage is being read when the server has no current reading", async () => {
    const resources = async (): Promise<Sample> => ({ run_id: 0, plan: { current: 0, weekly: 0, windows: [], reading: true } });
    render(<App client={fakeClient({ resources })} events={noEvents} />);
    const bar = screen.getByRole("banner");
    expect(await within(bar).findByText("Reading plan usage")).toBeInTheDocument();
    expect(within(bar).queryByRole("progressbar")).toBeNull();
  });

  it("reads plan usage again each minute, with no event to prompt it", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      let calls = 0;
      const resources = async (): Promise<Sample> => {
        calls++;
        return { run_id: 0, plan: { current: 0, weekly: 0, windows: [], reading: true } };
      };
      render(<App client={fakeClient({ resources })} events={noEvents} />);
      await screen.findByText("Reading plan usage");
      const before = calls;
      await act(async () => {
        await vi.advanceTimersByTimeAsync(60_000);
      });
      expect(calls).toBeGreaterThan(before);
    } finally {
      vi.useRealTimers();
    }
  });

  it("names its server and links to the other named servers that are up", async () => {
    const server = async () => ({
      name: "team",
      version: "v0.1.40",
      ui: true,
      server: "team",
      servers: [{ name: "me", ui: "http://127.0.0.1:7765/" }],
    });
    render(<App client={fakeClient({ server })} events={noEvents} />);
    const bar = screen.getByRole("banner");
    expect(await within(bar).findByText("team")).toBeInTheDocument();
    const others = within(bar).getByRole("navigation", { name: "Other servers" });
    expect(within(others).getByRole("link", { name: "me" })).toHaveAttribute("href", "http://127.0.0.1:7765/");
  });

  it("shows no server links when no other server is up, or the server is older", async () => {
    render(<App client={fakeClient()} events={noEvents} />);
    const bar = screen.getByRole("banner");
    await within(bar).findByText("studio");
    expect(within(bar).queryByRole("navigation", { name: "Other servers" })).toBeNull();
  });

  it("links to Needs you, Work and Setup from the side menu, and nothing else", async () => {
    render(<App client={fakeClient()} events={noEvents} />);
    const nav = screen.getByRole("navigation", { name: "Main" });
    const links = within(nav).getAllByRole("link");
    expect(links.map((l) => l.textContent?.replace(/\d+$/, ""))).toEqual(["Needs you", "Work", "Setup"]);
    expect(links.map((l) => l.getAttribute("href"))).toEqual(["#/needs", "#/work", "#/setup"]);
    await screen.findByText("studio");
  });

  it("routes to Needs you, Work and Setup from the menu", async () => {
    const user = userEvent.setup();
    render(<App client={fakeClient()} events={noEvents} />);
    for (const name of ["Work", "Setup", "Needs you"]) {
      await user.click(within(screen.getByRole("navigation", { name: "Main" })).getByRole("link", { name: new RegExp(`^${name}`) }));
      expect(await screen.findByRole("heading", { level: 1, name: new RegExp(`^${name}|^All clear|waiting on you`) })).toBeInTheDocument();
      expect(within(screen.getByRole("navigation", { name: "Main" })).getByRole("link", { name: new RegExp(`^${name}`) })).toHaveAttribute("aria-current", "page");
    }
  });

  it.each([
    ["#/home", "#/needs", "Needs you"],
    ["#/inbox", "#/needs", "Needs you"],
    ["#/plans", "#/needs", "Needs you"],
    ["#/runs/4", "#/work?run=4", "Work"],
    ["#/projects", "#/setup?section=repos", "Setup"],
    ["#/reports?run=3", "#/setup?section=reports&run=3", "Setup"],
  ])("an old page's address %s lands on %s, in %s", async (old, now, page) => {
    window.location.hash = old;
    render(<App client={fakeClient()} events={noEvents} />);
    expect(window.location.hash).toBe(now);
    expect(within(screen.getByRole("navigation", { name: "Main" })).getByRole("link", { name: new RegExp(`^${page}`) })).toHaveAttribute("aria-current", "page");
    await screen.findByText("studio");
  });

  it("feature 25: an old ticket page's address opens Work with that ticket's side panel", async () => {
    window.location.hash = "#/tickets/DEV-1?run=4";
    render(<App client={fakeClient()} events={noEvents} />);
    expect(window.location.hash).toBe("#/work?ticket=DEV-1&run=4");
    const panel = await screen.findByRole("dialog", { name: "Ticket DEV-1" });
    expect(await within(panel).findByRole("alert")).toHaveTextContent("DEV-1: no ticket");
    expect(within(screen.getByRole("navigation", { name: "Main" })).getByRole("link", { name: /^Work/ })).toHaveAttribute("aria-current", "page");
  });

  it("feature 34: opens the ticket typed into search in the side panel, over the page in use", async () => {
    const user = userEvent.setup();
    window.location.hash = "#/setup";
    render(<App client={fakeClient()} events={noEvents} />);
    await user.type(screen.getByRole("searchbox", { name: "Search tickets" }), " dev-12 {Enter}");
    const panel = await screen.findByRole("dialog", { name: "Ticket DEV-12" });
    expect(await within(panel).findByRole("alert")).toHaveTextContent("DEV-12: no ticket");
    expect(window.location.hash).toBe("#/setup");
    await user.click(within(panel).getByRole("button", { name: "Close the ticket" }));
    expect(screen.queryByRole("dialog", { name: "Ticket DEV-12" })).not.toBeInTheDocument();
  });

  it("feature 34: search finds a ticket another server builds, and reads it there", async () => {
    const user = userEvent.setup();
    const team = fakeClient({ ticket: vi.fn(async () => Promise.reject(new ApiError(404, "DEV-77: on team"))) });
    const work = async () => ({
      servers: [],
      runs: [],
      agents: [],
      activity: [],
      epics: [],
      tickets: [{ server: "team", run: 7, epic: "E", key: "DEV-77", stage: "building", total_seconds: 0, steps: [] }],
    });
    const on = vi.fn(() => team);
    render(<App client={fakeClient({ work, on })} events={noEvents} />);
    await user.type(screen.getByRole("searchbox", { name: "Search tickets" }), "dev-77{Enter}");
    const panel = await screen.findByRole("dialog", { name: "Ticket DEV-77" });
    expect(panel).toHaveTextContent("DEV-77 on team, run 7");
    expect(on).toHaveBeenCalledWith("team");
    expect(team.ticket).toHaveBeenCalledWith("DEV-77", 7);
  });

  it("opens a searched ticket in the newest run that holds it, not merely the latest run", async () => {
    const user = userEvent.setup();
    const runs = async () => [
      { run: { id: 9, epic: "later", state: "running" }, keys: ["DEV-20"], tickets: 1, merged: 0 },
      { run: { id: 4, epic: "afm", state: "running" }, keys: ["DEV-12", "DEV-13"], tickets: 2, merged: 0 },
    ];
    const ticket = vi.fn(async () => Promise.reject(new ApiError(404, "not found")));
    render(<App client={fakeClient({ runs, ticket })} events={noEvents} />);
    await user.type(screen.getByRole("searchbox", { name: "Search tickets" }), "dev-12{Enter}");
    expect(await screen.findByRole("dialog", { name: "Ticket DEV-12" })).toHaveTextContent("DEV-12, run 4");
    expect(ticket).toHaveBeenCalledWith("DEV-12", 4);
  });

  it("feature 29: an old resources address opens the run's resources beside Work", async () => {
    render(<App client={fakeClient()} events={noEvents} />);
    await act(async () => {
      window.location.hash = "#/resources?run=4";
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    expect(window.location.hash).toBe("#/work?run=4&view=resources");
    const panel = await screen.findByRole("dialog", { name: "Resources of run 4" });
    expect(await within(panel).findByRole("heading", { level: 1, name: "Resources · run 4" })).toBeInTheDocument();
    expect(await within(panel).findByRole("region", { name: "Plan usage" })).toBeInTheDocument();
    expect(within(screen.getByRole("navigation", { name: "Main" })).getByRole("link", { name: /^Work/ })).toHaveAttribute("aria-current", "page");
  });

  it("says when there is no plan usage yet", async () => {
    render(<App client={fakeClient({ resources: async () => Promise.reject(new ApiError(404, "no runs yet")) })} events={noEvents} />);
    expect(await screen.findByText("No plan usage yet")).toBeInTheDocument();
  });

  it("says how to sign in again when the server refuses the browser", async () => {
    const refused = async () => Promise.reject(new ApiError(401, "a valid token is required"));
    render(<App client={fakeClient({ server: refused, inbox: refused, resources: refused })} events={noEvents} />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Run afm ui to sign in again.");
  });

  it("refreshes the inbox count on a live event", async () => {
    let items: InboxItem[] = [];
    let push: (() => void) | undefined;
    const events = ({ onEvent }: { onEvent: (e: never) => void }) => {
      push = () => onEvent({} as never);
      return () => {};
    };
    render(<App client={fakeClient({ inbox: async () => items })} events={events} />);
    expect(await screen.findByRole("link", { name: "Waiting on you, no items" })).toBeInTheDocument();
    items = [{ kind: "merge", subject: "DEV-2", text: "ready" }];
    await act(async () => push?.());
    expect(await screen.findByRole("link", { name: "Waiting on you, 1 item" })).toBeInTheDocument();
  });

  it("counts the operator feed's items in the menu, as afm inbox lists them", async () => {
    const item = (id: string, server: string): FeedItem => ({
      id, server, kind: "plan", title: "Approve", why: "waits", unblocks: 1, details: "", options: [], typed: false,
    });
    const feed = async (): Promise<Feed> => ({ items: [item("plan:1", "own"), item("plan:4", "team"), item("plan:5", "team")], merging: [], resolved: [], undo_seconds: 10 });
    render(<App client={fakeClient({ feed, inbox: async () => [] })} events={noEvents} />);
    expect(await screen.findByRole("link", { name: "Waiting on you, 3 items" })).toBeInTheDocument();
    expect(document.title).toBe("(3) afm");
  });

  it("switches to the dark theme and remembers it", async () => {
    const user = userEvent.setup();
    render(<App client={fakeClient()} events={noEvents} />);
    expect(document.documentElement).not.toHaveClass("dark");
    await user.click(screen.getByRole("button", { name: "Dark theme" }));
    expect(document.documentElement).toHaveClass("dark");
    expect(localStorage.getItem("afm-theme")).toBe("dark");
    await user.click(screen.getByRole("button", { name: "Light theme" }));
    expect(document.documentElement).not.toHaveClass("dark");
  });

  it("opens the menu with a button at phone width", async () => {
    const user = userEvent.setup();
    render(<App client={fakeClient()} events={noEvents} />);
    const toggle = screen.getByRole("button", { name: "Menu" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    await user.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    await screen.findByText("studio");
  });
});
