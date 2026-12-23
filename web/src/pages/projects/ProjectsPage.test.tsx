import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import { type ApiClient, ApiError } from "@/api/client";
import type { Project, ProjectChange, Settings, TryResult, TryStep } from "@/api/types";
import { fakeClient } from "@/test/client";

// One kept project, shaped as GET /projects/acme answers.
const acme: Project = {
  name: "acme",
  pack: "/packs/acme",
  options: { Repo: "/src/acme", GitHubRepo: "acme/app", Base: "main", Checks: ["make lint", "make test"] },
  version: 3,
};

const settings: Settings = {
  builders: 4,
  qa: 2,
  reviewers: 1,
  max_agents: 8,
  max_sandbox: 4,
  turn_timeout: "1h30m0s",
  check_timeout: "30m0s",
  review_rounds: 2,
  poll: "1m0s",
  usage_max: 0.8,
  weekly_cap: 0,
  cpu_idle_floor: 25,
  cpu_idle_floor_off: false,
  cpu_idle_floor_default: true,
};

const history: ProjectChange[] = [
  { id: 1, project: "acme", by: "ann", changes: [{ field: "max_agents", from: "6", to: "8" }], at: "2026-11-27T09:00:00Z" },
  { id: 2, project: "acme", by: "bob", changes: [{ field: "base", from: "develop", to: "main" }], at: "2026-11-27T10:00:00Z" },
];

function setup(hash: string, over: Parameters<typeof fakeClient>[0] = {}) {
  const client = fakeClient({
    projects: vi.fn(async () => [acme]),
    project: vi.fn(async () => acme),
    projectSettings: vi.fn(async () => settings),
    projectHistory: vi.fn(async () => history),
    ...over,
  });
  window.location.hash = hash;
  render(<App client={client} events={() => () => {}} />);
  return client;
}

const section = (name: string) => screen.findByRole("region", { name });

// A project opens in Setup's side panel, beside the Repos section that
// lists it and offers Add a repo.
const at = (name: string) => `#/setup?section=repos&project=${name}`;
const dialog = async (name = "acme") => within(await screen.findByRole("dialog", { name: `Project ${name}` }));

beforeEach(() => window.localStorage.clear());

describe("a project's page", () => {
  it("edits the project in place, sending only what changed and who changed it", async () => {
    const user = userEvent.setup();
    const updateProject = vi.fn(async () => ({ ...acme, options: { ...acme.options, Base: "develop" }, version: 4 }));
    const client = setup(at("acme"), { updateProject });
    expect(await (await dialog()).findByRole("heading", { level: 2, name: "acme" })).toBeInTheDocument();
    await user.type(screen.getByLabelText("Your name"), "carol");
    const form = within(await section("Project"));
    const base = form.getByLabelText("Base branch");
    expect(base).toHaveValue("main");
    expect(form.getByLabelText("Checks")).toHaveValue("make lint\nmake test");
    await user.clear(base);
    await user.type(base, "develop");
    await user.click(form.getByRole("button", { name: "Save project" }));
    expect(updateProject).toHaveBeenCalledWith("acme", "carol", { base: "develop" });
    expect(await form.findByRole("status")).toHaveTextContent("Saved");
    expect(client.projectHistory).toHaveBeenCalledTimes(2);
    expect(window.localStorage.getItem("afm.by")).toBe("carol");
  });

  it("saves another repo of the project, with its path, base and checks, and reads it back", async () => {
    const user = userEvent.setup();
    const web = { GitHubRepo: "acme/web", Repo: "/src/web", Base: "develop", Checks: ["npm test"] };
    const updateProject = vi.fn(async () => ({ ...acme, options: { ...acme.options, OtherRepos: [web] }, version: 4 }));
    setup(at("acme"), { updateProject });
    await user.type(await screen.findByLabelText("Your name"), "carol");
    const form = within(await section("Project"));
    await user.click(form.getByRole("button", { name: "Add a repo" }));
    await user.type(form.getByLabelText("GitHub repository of repo 2"), "acme/web");
    await user.type(form.getByLabelText("Repository path of repo 2"), "/src/web");
    await user.type(form.getByLabelText("Base branch of repo 2"), "develop");
    await user.type(form.getByLabelText("Checks of repo 2"), "npm test");
    await user.click(form.getByRole("button", { name: "Save project" }));
    expect(updateProject).toHaveBeenCalledWith("acme", "carol", { other_repos: [web] });
    expect(await form.findByRole("status")).toHaveTextContent("Saved");
  });

  it("shows a project's other repos, and removing one saves the rest", async () => {
    const user = userEvent.setup();
    const web = { GitHubRepo: "acme/web", Repo: "/src/web", Base: "develop", Checks: ["npm test"] };
    const kept: Project = { ...acme, options: { ...acme.options, OtherRepos: [web] } };
    const updateProject = vi.fn(async () => ({ ...acme, version: 4 }));
    setup(at("acme"), { project: vi.fn(async () => kept), updateProject });
    await user.type(await screen.findByLabelText("Your name"), "carol");
    const form = within(await section("Project"));
    expect(form.getByLabelText("GitHub repository of repo 2")).toHaveValue("acme/web");
    expect(form.getByLabelText("Repository path of repo 2")).toHaveValue("/src/web");
    expect(form.getByLabelText("Base branch of repo 2")).toHaveValue("develop");
    expect(form.getByLabelText("Checks of repo 2")).toHaveValue("npm test");
    await user.click(form.getByRole("button", { name: "Remove repo 2" }));
    await user.click(form.getByRole("button", { name: "Save project" }));
    expect(updateProject).toHaveBeenCalledWith("acme", "carol", { other_repos: [] });
  });

  it("keeps an other repo's remote and worktrees, which the form does not edit, when it saves", async () => {
    const user = userEvent.setup();
    const web = { GitHubRepo: "acme/web", Repo: "/src/web", Base: "develop", Remote: "up", Worktrees: "/wt/web" };
    const kept: Project = { ...acme, options: { ...acme.options, OtherRepos: [web] } };
    const updateProject = vi.fn(async () => ({ ...kept, version: 4 }));
    setup(at("acme"), { project: vi.fn(async () => kept), updateProject });
    await user.type(await screen.findByLabelText("Your name"), "carol");
    const form = within(await section("Project"));
    const base = form.getByLabelText("Base branch of repo 2");
    await user.clear(base);
    await user.type(base, "main");
    await user.type(form.getByLabelText("Checks of repo 2"), "npm test");
    await user.click(form.getByRole("button", { name: "Save project" }));
    expect(updateProject).toHaveBeenCalledWith("acme", "carol", {
      other_repos: [{ GitHubRepo: "acme/web", Repo: "/src/web", Base: "main", Remote: "up", Worktrees: "/wt/web", Checks: ["npm test"] }],
    });
  });

  it("keeps a refused other repo next to the repos", async () => {
    const user = userEvent.setup();
    const updateProject = vi.fn(async () => Promise.reject(new ApiError(400, "other_repos repo acme/web has no folder", "other_repos", "repo acme/web has no folder")));
    setup(at("acme"), { updateProject });
    await user.type(await screen.findByLabelText("Your name"), "carol");
    const form = within(await section("Project"));
    await user.click(form.getByRole("button", { name: "Add a repo" }));
    await user.type(form.getByLabelText("GitHub repository of repo 2"), "acme/web");
    await user.click(form.getByRole("button", { name: "Save project" }));
    expect(await form.findByText("repo acme/web has no folder")).toBeInTheDocument();
  });

  it("keeps a valid settings change and shows it in the history", async () => {
    const user = userEvent.setup();
    const kept = { ...settings, max_agents: 9, poll: "30s" };
    const setProjectSettings = vi.fn(async () => kept);
    const after: ProjectChange[] = [
      ...history,
      {
        id: 3,
        project: "acme",
        by: "carol",
        changes: [
          { field: "max_agents", from: "8", to: "9" },
          { field: "poll", from: "1m0s", to: "30s" },
        ],
        at: "2026-11-28T09:00:00Z",
      },
    ];
    const projectHistory = vi.fn().mockResolvedValueOnce(history).mockResolvedValue(after);
    setup(at("acme"), { setProjectSettings, projectHistory });
    await user.type(await screen.findByLabelText("Your name"), "carol");
    const form = within(await section("Settings"));
    const cap = await form.findByLabelText("Agent cap");
    expect(cap).toHaveValue(8);
    const floor = form.getByLabelText("CPU idle floor");
    expect(floor).toHaveValue(25);
    expect(floor).toHaveAccessibleDescription(/In force: 25% \(default\)/);
    await user.clear(cap);
    await user.type(cap, "9");
    const poll = form.getByLabelText("Poll interval");
    await user.clear(poll);
    await user.type(poll, "30s");
    await user.click(form.getByRole("button", { name: "Save settings" }));
    expect(setProjectSettings).toHaveBeenCalledWith("acme", "carol", { max_agents: 9, poll: "30s" });
    expect(await form.findByRole("status")).toHaveTextContent("Saved");
    const list = within(await section("History"));
    expect(await list.findByText(/carol changed Agent cap from 8 to 9/)).toBeInTheDocument();
    expect(list.getByText(/carol changed Poll interval from 1m0s to 30s/)).toBeInTheDocument();
  });

  it("shows a refused setting next to the field the server names", async () => {
    const user = userEvent.setup();
    const refusal = new ApiError(400, "max_agents must be at least 4 (the architect, a builder, QA and a reviewer)", "max_agents",
      "must be at least 4 (the architect, a builder, QA and a reviewer)");
    const setProjectSettings = vi.fn(async () => Promise.reject(refusal));
    setup(at("acme"), { setProjectSettings });
    await user.type(await screen.findByLabelText("Your name"), "carol");
    const form = within(await section("Settings"));
    const cap = await form.findByLabelText("Agent cap");
    await user.clear(cap);
    await user.type(cap, "2");
    await user.click(form.getByRole("button", { name: "Save settings" }));
    expect(await form.findByText(/must be at least 4/)).toBeInTheDocument();
    expect(cap).toHaveAttribute("aria-invalid", "true");
    expect(cap).toHaveAccessibleDescription(/must be at least 4/);
    expect(form.getByLabelText("Poll interval")).not.toHaveAttribute("aria-invalid");
    expect(form.queryByRole("status")).not.toBeInTheDocument();
  });

  it("shows a refusal for who is changing it next to the name", async () => {
    const user = userEvent.setup();
    const setProjectSettings = vi.fn(async () =>
      Promise.reject(new ApiError(400, "by who is changing the settings is required", "by", "who is changing the settings is required")),
    );
    setup(at("acme"), { setProjectSettings });
    const form = within(await section("Settings"));
    const qa = await form.findByLabelText("QA agents");
    await user.clear(qa);
    await user.type(qa, "3");
    await user.click(form.getByRole("button", { name: "Save settings" }));
    expect(setProjectSettings).toHaveBeenCalledWith("acme", "", { qa: 3 });
    expect(await screen.findByLabelText("Your name")).toHaveAccessibleDescription("who is changing the settings is required");
  });

  it("lists the history newest first: who changed what, from what to what", async () => {
    setup(at("acme"));
    const items = within(await section("History")).getAllByRole("listitem");
    expect(items).toHaveLength(2);
    expect(items[0]).toHaveTextContent("bob changed Base branch from develop to main");
    expect(items[1]).toHaveTextContent("ann changed Agent cap from 6 to 8");
  });

  it("says when a project has no changes yet", async () => {
    setup(at("acme"), { projectHistory: vi.fn(async () => []) });
    expect(await within(await section("History")).findByText("No changes yet.")).toBeInTheDocument();
  });

  it("says a missing project could not be read", async () => {
    setup(at("nope"), { project: vi.fn(async () => Promise.reject(new ApiError(404, "project nope not found"))) });
    expect(await (await dialog("nope")).findByRole("alert")).toHaveTextContent("project nope not found");
  });
});

describe("trying a project's stack", () => {
  const passed: TryResult = { passed: true, dir: "/wt/try-1", branch: "afm/try-1", recipe: "web", steps: [], peak_memory: 512 * 2 ** 20 };

  async function tryAcme(tryStack: ApiClient["tryStack"]) {
    const user = userEvent.setup();
    setup(at("acme"), { tryStack });
    await user.click(await (await dialog()).findByRole("button", { name: "Try the stack" }));
    return section("Stack try: acme");
  }

  it("tries the project's stack, showing each step with its time, the peak memory and the result", async () => {
    const tryStack = vi.fn(async (_p: string, onStep: (s: TryStep) => void) => {
      onStep({ name: "stack up", status: "running" });
      onStep({ name: "stack up", status: "passed", took: 12.3e9 });
      onStep({ name: "teardown", status: "passed", took: 1e9 });
      return passed;
    });
    const panel = await tryAcme(tryStack);
    expect(tryStack).toHaveBeenCalledWith("acme", expect.any(Function), expect.any(AbortSignal));
    expect(await within(panel).findByText("The stack passed: a run's ticket stacks will start.")).toBeInTheDocument();
    const steps = within(panel).getAllByRole("listitem");
    expect(steps[0]).toHaveTextContent("stack up");
    expect(steps[0]).toHaveTextContent("passed");
    expect(steps[0]).toHaveTextContent("12.3s");
    expect(panel).toHaveTextContent("Peak memory 512 MB");
    expect(panel).toHaveTextContent("[stacks.web]");
  });

  it("shows the failing step's output and the service logs", async () => {
    const failed: TryStep = { name: "setup", status: "failed", output: "migrate: no such table", logs: "db-1 | FATAL: boom" };
    const panel = await tryAcme(vi.fn(async () => ({ ...passed, passed: false, failed, steps: [failed] })));
    expect(await within(panel).findByText("The stack failed at setup.")).toBeInTheDocument();
    expect(panel).toHaveTextContent("migrate: no such table");
    expect(panel).toHaveTextContent("db-1 | FATAL: boom");
  });

  it("says why a try could not start", async () => {
    const panel = await tryAcme(vi.fn(async () => Promise.reject(new ApiError(400, "no stack to try"))));
    expect(await within(panel).findByRole("alert")).toHaveTextContent("no stack to try");
  });

  it("stops a try by hanging up, which has the server tear it down", async () => {
    const user = userEvent.setup();
    let signal: AbortSignal | undefined;
    const tryStack = vi.fn(
      (_p: string, _on: (s: TryStep) => void, s?: AbortSignal) =>
        new Promise<TryResult>((_resolve, reject) => {
          signal = s;
          s?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")));
        }),
    );
    const panel = await tryAcme(tryStack);
    await user.click(within(panel).getByRole("button", { name: "Stop the try" }));
    expect(signal?.aborted).toBe(true);
    expect(await within(panel).findByText(/stopped/)).toBeInTheDocument();
  });
});
