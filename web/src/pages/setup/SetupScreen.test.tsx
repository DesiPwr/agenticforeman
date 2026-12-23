import { StrictMode } from "react";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import type { Capacity, Connection, EpicPin, RepoInspection, Switch } from "@/api/setup";
import type { EpicRow, Project } from "@/api/types";
import { fakeClient } from "@/test/client";

// The Setup screen's sections, against a fake API shaped as
// GET /switches, /connections, /capacity and POST /repos/inspect answer.
const switches: Switch[] = [
  { name: "merge_ready", label: "Merge green, approved, mergeable pull requests", means: "Your Claude session merges it.", on: false, default: false },
  { name: "rerun_failed_check", label: "Re-run a failed check once before asking", means: "A flaky check is re-run once.", on: true, default: true },
  { name: "reask_reviewers", label: "Ask reviewers again on a schedule", means: "Reviewers are asked again.", on: false, default: false },
  { name: "reach_when_away", label: "Reach me through my Claude session when I am away", means: "Sent to your session.", on: false, default: false },
];

const connections: Connection[] = [
  { name: "tracker", kind: "tracker", label: "Tracker (linear)", state: "up", checked_at: "2026-12-12T10:00:00Z" },
  { name: "mcp:jira", kind: "mcp", label: "MCP server jira", state: "down", detail: "Failed to connect", fix: "Turn your VPN on.", checked_at: "2026-12-12T10:00:00Z" },
];

const capacity: Capacity = {
  machine: {
    cpus: 10,
    free_memory_mb: 8192,
    load: 2.5,
    load_cap: 10,
    memory_floor_mb: 2048,
    cpu_idle: 80,
    cpu_idle_floor: 25,
    cpu_idle_floor_default: true,
    room: true,
  },
  projects: [{ name: "widgets", builders: 4, qa: 2, reviewers: 1, max_agents: 6, cpu_idle_floor: 10, cpu_idle_floor_default: false }],
  servers: [
    { name: "own", this: true, state: "up", version: "v1.2.0" },
    { name: "gone", state: "down", detail: "connection refused" },
  ],
};

const project: Project = { name: "widgets", options: { GitHubRepo: "acme/widgets", Base: "main", Checks: ["make test"] } };

const epics: EpicRow[] = [
  { epic: "SHOP-1", path: "/docs/shop.md", name: "shop", latest: "1.2", prototype: "ff0a78ee", stage: "building" } as EpicPin,
];

const inspection: RepoInspection = {
  address: "acme/gadgets",
  name: "gadgets",
  github_repo: "acme/gadgets",
  clone: "/home/a/.afm/repos/acme/gadgets",
  base: "trunk",
  checks: ["make lint", "make test"],
  test_command: "go test -run {test} {package}",
  compose: ["compose.yaml"],
  notes: [],
};

function open(hash = "#/setup", over: Parameters<typeof fakeClient>[0] = {}) {
  const client = fakeClient({
    switches: vi.fn(async () => switches),
    setSwitch: vi.fn(async (name: string, on: boolean) => {
      const s = switches.find((x) => x.name === name);
      if (!s) throw new Error(`no switch ${name}`);
      return { ...s, on, by: "you" };
    }),
    connections: vi.fn(async () => connections),
    capacity: vi.fn(async () => capacity),
    projects: vi.fn(async () => [project]),
    epics: vi.fn(async () => epics),
    inspectRepo: vi.fn(async () => inspection),
    createProject: vi.fn(async () => ({ name: "gadgets", options: {} })),
    ...over,
  });
  window.location.hash = hash;
  render(<App client={client} events={() => () => {}} />);
  return client;
}

// rowOf is the list item holding el.
function rowOf(el: HTMLElement): HTMLElement {
  const li = el.closest("li");
  if (!li) throw new Error("not in a list item");
  return li;
}

const section = (name: string) => screen.findByRole("region", { name });

describe("setup screen", () => {
  it("renders every section", async () => {
    open();
    for (const name of ["What afm does without asking", "Repos", "Connections", "Capacity and servers", "Checks"]) {
      expect(await section(name)).toBeInTheDocument();
    }
  });

  it("shows each switch with one line on what it means, and flips one through the API", async () => {
    const client = open();
    const box = await section("What afm does without asking");
    const merge = await within(box).findByRole("switch", { name: /Merge green/ });
    expect(merge).toHaveAttribute("aria-checked", "false");
    expect(within(box).getByRole("switch", { name: /Re-run a failed check/ })).toHaveAttribute("aria-checked", "true");
    expect(within(box).getByText("Your Claude session merges it.")).toBeInTheDocument();
    // No switch approves or starts a plan, and the section says so.
    expect(within(box).getAllByRole("switch").filter((s) => /plan/i.test(s.textContent ?? ""))).toEqual([]);
    expect(within(box).getByText(/approving or starting a plan always waits on you/i)).toBeInTheDocument();
    fireEvent.click(merge);
    await waitFor(() => expect(merge).toHaveAttribute("aria-checked", "true"));
    expect(client.setSwitch).toHaveBeenCalledWith("merge_ready", true);
  });

  it("lists each project with its base and checks, linking to its page", async () => {
    open();
    const box = await section("Repos");
    const link = await within(box).findByRole("link", { name: "widgets" });
    expect(link).toHaveAttribute("href", "#/setup?section=repos&project=widgets");
    const row = rowOf(link);
    expect(row).toHaveTextContent("acme/widgets");
    expect(row).toHaveTextContent("main");
    expect(row).toHaveTextContent("make test");
  });

  it("shows each project's one-test commands, the unnamed one and each named one", async () => {
    const named: Project = {
      name: "widgets",
      options: {
        ...project.options,
        TestCommand: "go test -run {test} {package}",
        TestCommands: { go: "go test -run {test} {package}", e2e: "npx playwright test -g {test} {package}" },
      },
    };
    open("#/setup", { projects: vi.fn(async () => [named]) });
    const row = rowOf(await within(await section("Repos")).findByRole("link", { name: "widgets" }));
    expect(row).toHaveTextContent("one-test: go test -run {test} {package}");
    expect(row).toHaveTextContent("e2e: npx playwright test -g {test} {package}");
    expect(row).toHaveTextContent("go: go test -run {test} {package}");
  });

  it("adds a repo from its address: reads its base, checks and test setup, then creates it once confirmed", async () => {
    const client = open();
    const box = await section("Repos");
    fireEvent.click(within(box).getByRole("button", { name: "Add a repo" }));
    fireEvent.change(within(box).getByLabelText("Repository address"), { target: { value: "acme/gadgets" } });
    fireEvent.click(within(box).getByRole("button", { name: "Read the repo" }));
    expect(await within(box).findByLabelText("Base branch")).toHaveValue("trunk");
    expect(within(box).getByLabelText("Checks")).toHaveValue("make lint\nmake test");
    expect(within(box).getByText(/compose.yaml/)).toBeInTheDocument();
    expect(client.inspectRepo).toHaveBeenCalledWith("acme/gadgets");
    fireEvent.click(within(box).getByRole("button", { name: "Confirm and add" }));
    await waitFor(() => expect(client.createProject).toHaveBeenCalled());
    expect(client.createProject).toHaveBeenCalledWith({
      name: "gadgets",
      pack: "",
      options: {
        Repo: "/home/a/.afm/repos/acme/gadgets",
        GitHubRepo: "acme/gadgets",
        Base: "trunk",
        Remote: "origin",
        Checks: ["make lint", "make test"],
        TestCommand: "go test -run {test} {package}",
        Compose: ["compose.yaml"],
      },
    });
  });

  it("opens Add a repo filled with the address a Needs you item names", async () => {
    open("#/setup?section=repos&add=acme%2Fgadgets");
    const box = await section("Repos");
    expect(await within(box).findByLabelText("Repository address")).toHaveValue("acme/gadgets");
  });

  it("shows each connection live, a red one saying what to do, and checks again", async () => {
    const client = open();
    const box = await section("Connections");
    const down = rowOf(await within(box).findByText("MCP server jira"));
    expect(down).toHaveTextContent("Down");
    expect(down).toHaveTextContent("Turn your VPN on.");
    expect((await within(box).findByText("Tracker (linear)")).closest("li")).toHaveTextContent("Up");
    fireEvent.click(within(box).getByRole("button", { name: "Check again" }));
    await waitFor(() => expect(client.connections).toHaveBeenCalledWith(true));
  });

  it("shows capacity, servers, documents followed with their prototype, reports and logs", async () => {
    open();
    const box = await section("Capacity and servers");
    expect(await within(box).findByText(/10 CPUs/)).toBeInTheDocument();
    expect(within(box).getByText(/widgets: 4 builders, 2 QA, 1 reviewer, 6 agents at most/)).toHaveTextContent("CPU idle floor 10%");
    expect(within(box).getByText(/10 CPUs/)).toHaveTextContent("CPU 80% idle, floor 25% (default)");
    expect(within(box).getByText("own").closest("li")).toHaveTextContent("v1.2.0");
    expect(within(box).getByText("gone").closest("li")).toHaveTextContent("Down");
    expect((await within(box).findByText("shop")).closest("li")).toHaveTextContent("ff0a78ee");
    expect(within(box).getByRole("link", { name: /Morning report/ })).toHaveAttribute("href", "#/setup?section=reports");
    expect(within(box).getByRole("link", { name: /Logs/ })).toHaveAttribute("href", "#/setup?section=logs");
  });
});

// The features the old Projects, Reports and Logs pages carried, now in
// Setup (docs/ui/feature-map.md).
describe("Setup, the old pages' features", () => {
  it("feature 30: a repo opens beside Setup with its fields, settings and history", async () => {
    const project = vi.fn(async () => ({ name: "widgets", options: { GitHubRepo: "acme/widgets", Base: "main", Checks: ["make test"] } }));
    const projectSettings = vi.fn(async () => ({ builders: 4 }) as never);
    const projectHistory = vi.fn(async () => []);
    open("#/setup?section=repos", { project, projectSettings, projectHistory });
    fireEvent.click(await within(await section("Repos")).findByRole("link", { name: "widgets" }));
    const panel = await screen.findByRole("dialog", { name: "Project widgets" });
    expect(await within(panel).findByRole("heading", { level: 2, name: "widgets" })).toBeInTheDocument();
    expect(project).toHaveBeenCalledWith("widgets");
    expect(projectSettings).toHaveBeenCalledWith("widgets");
    expect(projectHistory).toHaveBeenCalledWith("widgets");
  });

  it("feature 31: tries a repo's ticket stack from its panel", async () => {
    const project = vi.fn(async () => ({ name: "widgets", options: {} }));
    const tryStack = vi.fn(async () => new Promise<never>(() => {}));
    open("#/setup?section=repos&project=widgets", { project, projectSettings: vi.fn(async () => ({}) as never), projectHistory: vi.fn(async () => []), tryStack });
    const panel = await screen.findByRole("dialog", { name: "Project widgets" });
    fireEvent.click(await within(panel).findByRole("button", { name: "Try the stack" }));
    expect(await within(panel).findByRole("button", { name: "Stop the try" })).toBeInTheDocument();
    expect(tryStack).toHaveBeenCalledWith("widgets", expect.any(Function), expect.anything());
  });

  // Guards: every way the panel can send a try names the project.
  // Each passes on main too; they keep it that way.
  it("feature 31: a try stopped, closed and tried again names the project both times", async () => {
    const project = vi.fn(async () => ({ name: "widgets", options: {} }));
    const tryStack = vi.fn(async () => new Promise<never>(() => {}));
    open("#/setup?section=repos&project=widgets", { project, projectSettings: vi.fn(async () => ({}) as never), projectHistory: vi.fn(async () => []), tryStack });
    const panel = await screen.findByRole("dialog", { name: "Project widgets" });
    fireEvent.click(await within(panel).findByRole("button", { name: "Try the stack" }));
    fireEvent.click(await within(panel).findByRole("button", { name: "Stop the try" }));
    fireEvent.click(await within(panel).findByRole("button", { name: "Close" }));
    fireEvent.click(await within(panel).findByRole("button", { name: "Try the stack" }));
    await waitFor(() => expect(tryStack).toHaveBeenCalledTimes(2));
    expect(tryStack.mock.calls.map((c) => (c as unknown[])[0])).toEqual(["widgets", "widgets"]);
  });

  it("feature 31: a panel remounted as StrictMode does names the project on every try it sends", async () => {
    const tryStack = vi.fn(async () => new Promise<never>(() => {}));
    const client = fakeClient({
      projects: vi.fn(async () => [project]),
      project: vi.fn(async () => ({ name: "widgets", options: {} })),
      projectSettings: vi.fn(async () => ({}) as never),
      projectHistory: vi.fn(async () => []),
      tryStack,
    });
    window.location.hash = "#/setup?section=repos&project=widgets";
    render(
      <StrictMode>
        <App client={client} events={() => () => {}} />
      </StrictMode>,
    );
    const panel = await screen.findByRole("dialog", { name: "Project widgets" });
    fireEvent.click(await within(panel).findByRole("button", { name: "Try the stack" }));
    await waitFor(() => expect(tryStack).toHaveBeenCalled());
    for (const c of tryStack.mock.calls) expect((c as unknown[])[0]).toBe("widgets");
  });

  it("feature 31: offers no try until the project has loaded, then names it", async () => {
    let loaded: (p: Project) => void = () => {};
    const project = vi.fn(() => new Promise<Project>((resolve) => (loaded = resolve)));
    const tryStack = vi.fn(async () => new Promise<never>(() => {}));
    open("#/setup?section=repos&project=widgets", { project, projectSettings: vi.fn(async () => ({}) as never), projectHistory: vi.fn(async () => []), tryStack });
    const panel = await screen.findByRole("dialog", { name: "Project widgets" });
    await waitFor(() => expect(project).toHaveBeenCalledWith("widgets"));
    const early = within(panel).queryByRole("button", { name: "Try the stack" });
    if (early) fireEvent.click(early);
    expect(early === null || early.hasAttribute("disabled")).toBe(true);
    expect(tryStack).not.toHaveBeenCalled();
    loaded({ name: "widgets", options: {} });
    fireEvent.click(await within(panel).findByRole("button", { name: "Try the stack" }));
    await waitFor(() => expect(tryStack).toHaveBeenCalledWith("widgets", expect.any(Function), expect.anything()));
  });

  it("feature 31: a try the server refuses says why in the panel and can be closed", async () => {
    const project = vi.fn(async () => ({ name: "widgets", options: {} }));
    const tryStack = vi.fn(async () => Promise.reject(new Error("no stack to try: name the pack's recipe")));
    open("#/setup?section=repos&project=widgets", { project, projectSettings: vi.fn(async () => ({}) as never), projectHistory: vi.fn(async () => []), tryStack });
    const panel = await screen.findByRole("dialog", { name: "Project widgets" });
    fireEvent.click(await within(panel).findByRole("button", { name: "Try the stack" }));
    expect(await within(panel).findByText(/The try could not run: no stack to try/)).toBeInTheDocument();
    expect(within(panel).getByRole("button", { name: "Close" })).toBeInTheDocument();
  });

  it("feature 28: the morning report opens beside Setup, for the run its address names", async () => {
    const report = vi.fn(async () => Promise.reject(new Error("no run 3 in this test")));
    open("#/setup?section=reports&run=3", { report });
    expect(await screen.findByRole("dialog", { name: "Morning report of run 3" })).toBeInTheDocument();
    await waitFor(() => expect(report).toHaveBeenCalledWith(3));
  });

  it("feature 33: the logs open beside Setup, for the latest run with none named", async () => {
    const runLog = vi.fn(async () => Promise.reject(new Error("no run in this test")));
    open("#/setup?section=logs", { runLog });
    expect(await screen.findByRole("dialog", { name: "Logs, latest run" })).toBeInTheDocument();
    await waitFor(() => expect(runLog).toHaveBeenCalled());
  });

  it("feature 32: Setup's checks stay in Setup", async () => {
    open();
    expect(await section("Checks")).toBeInTheDocument();
  });
});
