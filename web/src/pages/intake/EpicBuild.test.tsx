import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import type { Epic, Project } from "@/api/types";
import { fakeClient } from "@/test/client";

// The fixtures are shaped as GET /epics/{epic} writes them
// (internal/api/epics.go): three tickets created, none in a run yet.
function epic(over: Partial<Epic> = {}): Epic {
  return {
    epic: "SHOP-100",
    path: "/src/product/docs/shop.md",
    name: "shop",
    latest: "1.10",
    intake: 7,
    stage: "ready to build",
    open: 0,
    waiting: 0,
    created: 3,
    built: 0,
    auto_apply: false,
    to_build: ["SHOP-1", "SHOP-2", "SHOP-3"],
    can_build: true,
    questions: [],
    drafts: [],
    changes: [],
    applied: [],
    repos: ["shop"],
    versions: [],
    ...over,
  };
}

const shop: Project = { name: "shop", options: { GitHubRepo: "acme/shop", Repo: "/src/shop" } };
const web: Project = { name: "web", options: { GitHubRepo: "acme/web", Repo: "/src/web" } };

// setup opens the epic in Work's side panel and gives the queries of that
// panel, so the Work screen around it is not searched.
function setup(over: Parameters<typeof fakeClient>[0] = {}) {
  const client = fakeClient({ projects: async () => [web, shop], ...over });
  window.location.hash = "#/work?epic=SHOP-100";
  render(<App client={client} events={() => () => {}} />);
  return within(screen.getByRole("dialog", { name: "Epic SHOP-100" }));
}

afterEach(() => vi.restoreAllMocks());

describe("building an epic from its page", () => {
  it("shows the stages through built, with following the PRD as a badge beside them", async () => {
    const readAt = new Date(Date.now() - 4 * 60_000).toISOString();
    const p = setup({ epic: async () => epic({ read_at: readAt }) });
    const stages = await p.findByRole("list", { name: "Stages" });
    expect(within(stages).getAllByRole("listitem").map((li) => li.textContent)).toEqual([
      "reading",
      "reviewing",
      "waiting on questions",
      "drafting",
      "drafts ready",
      "tickets created",
      "ready to build",
      "planning",
      "plan waiting for approval",
      "building",
      "built",
    ]);
    expect(within(stages).getByText("ready to build")).toHaveAttribute("aria-current", "step");
    expect(within(stages).queryByText("watching")).not.toBeInTheDocument();
    expect(p.getByRole("status", { name: "PRD" })).toHaveTextContent("PRD watched, v1.10, read 4 min ago");
  });

  it("says when GitHub's API limit is low, and only then", async () => {
    const p = setup({ epic: async () => epic({ github_limit: "GitHub API limit low, resets at 20:17" }) });
    expect(await p.findByText("GitHub API limit low, resets at 20:17")).toHaveAttribute("role", "status");
  });

  it("shows no GitHub notice with plenty of the limit left", async () => {
    const p = setup({ epic: async () => epic() });
    await p.findByRole("list", { name: "Stages" });
    expect(p.queryByText(/GitHub API limit low/)).not.toBeInTheDocument();
  });

  it("shows Start building only when every draft is created and nothing builds", async () => {
    const p = setup({ epic: async () => epic({ stage: "drafts ready", waiting: 1, can_build: false }) });
    await p.findByRole("list", { name: "Stages" });
    expect(p.queryByRole("button", { name: /Start building|Build \d/ })).not.toBeInTheDocument();
  });

  it("hides Start building while a run of the epic builds, and links the run with how many are built", async () => {
    const p = setup({ epic: async () => epic({ stage: "building", can_build: false, to_build: [], built: 1, build_run: 12, build_run_state: "running" }) });
    const stages = await p.findByRole("list", { name: "Stages" });
    expect(within(stages).getByText("building (1 of 3 built)")).toHaveAttribute("aria-current", "step");
    expect(p.getByRole("link", { name: "Open run 12" })).toHaveAttribute("href", "#/work?run=12");
    expect(p.queryByRole("button", { name: /Start building|Build \d/ })).not.toBeInTheDocument();
  });

  it("links a plan that waits for approval, and says nothing builds until it is approved", async () => {
    const p = setup({ epic: async () => epic({ stage: "building", can_build: false, to_build: [], build_run: 12, build_run_state: "planned" }) });
    expect(await p.findByRole("link", { name: "Approve run 12's plan" })).toHaveAttribute("href", "#/needs?plan=12");
    expect(p.getByRole("status", { name: "Stage" })).toHaveTextContent("Nothing builds until a person approves it");
  });

  it("reads planning while the plan is made, linking it, and reads the epic again until the plan is recorded", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const started = new Date(Date.now() - 4 * 60_000).toISOString();
      let calls = 0;
      const read = vi.fn(async () =>
        ++calls === 1
          ? epic({ stage: "planning", can_build: false, planning: true, build_run: 19, build_run_state: "planned", plan_state: "planning", started_at: started })
          : epic({ stage: "plan waiting for approval", can_build: false, to_build: [], build_run: 19, build_run_state: "planned", plan_state: "waiting" }),
      );
      const p = setup({ epic: read });
      const stages = await p.findByRole("list", { name: "Stages" });
      expect(within(stages).getByText("planning")).toHaveAttribute("aria-current", "step");
      expect(p.getByRole("status", { name: "Stage" })).toHaveTextContent("Planning the run of 3 tickets; nothing builds until a person approves the plan.");
      expect(p.getByRole("link", { name: "Watch run 19's plan" })).toHaveAttribute("href", "#/needs?plan=19");
      await act(async () => {
        await vi.advanceTimersByTimeAsync(5_000);
      });
      expect(await within(stages).findByText("plan waiting for approval")).toHaveAttribute("aria-current", "step");
      expect(p.getByRole("link", { name: "Approve run 19's plan" })).toHaveAttribute("href", "#/needs?plan=19");
    } finally {
      vi.useRealTimers();
    }
  });

  it("says a plan failed, with its error and a way to plan again", async () => {
    const p = setup({
      epic: async () =>
        epic({ stage: "plan failed", build_run: 19, build_run_state: "stopped", plan_state: "failed", build_error: "architect turn: usage cap reached" }),
    });
    const stage = await p.findByRole("status", { name: "Stage" });
    expect(stage).toHaveTextContent("Run 19's plan failed: architect turn: usage cap reached.");
    expect(p.getByRole("link", { name: "See run 19's plan" })).toHaveAttribute("href", "#/needs?plan=19");
    expect(p.getByRole("button", { name: "Plan again" })).toBeInTheDocument();
    expect(p.queryByText(/did not start/)).not.toBeInTheDocument();
  });

  it("asks the first time for a project and options, defaulting to 6 builders, usage max 0.93 and weekly cap 0.95", async () => {
    const user = userEvent.setup();
    const buildEpic = vi.fn(async () => epic({ stage: "building", can_build: false, planning: true }));
    const p = setup({ epic: async () => epic(), buildEpic });
    await user.click(await p.findByRole("button", { name: "Start building" }));
    const form = p.getByRole("form", { name: "Build options" });
    const project = within(form).getByLabelText("Project for shop");
    expect(within(project).getAllByRole("option").map((o) => o.textContent)).toEqual(["shop"]);
    expect(within(form).getByLabelText("Builders")).toHaveValue(6);
    expect(within(form).getByLabelText("Usage max")).toHaveValue(0.93);
    expect(within(form).getByLabelText("Weekly cap")).toHaveValue(0.95);
    expect(buildEpic).not.toHaveBeenCalled();
    await user.click(within(form).getByRole("button", { name: "Save and make the plan" }));
    expect(buildEpic).toHaveBeenCalledWith("SHOP-100", { project: "shop", builders: 6, usage_max: 0.93, weekly_cap: 0.95 });
    expect(await p.findByRole("status", { name: "Stage" })).toHaveTextContent("Planning");
    // The page says the plan is being made and will need approval, so the
    // button is not taken for approving the plan.
    expect(p.getByRole("status", { name: "Plan under way" })).toHaveTextContent(
      "afm's architect is making the plan of 3 tickets now. Nothing builds yet: when the plan is ready it waits on this page for your approval.",
    );
  });

  it("says when no kept project holds the epic's repos", async () => {
    const user = userEvent.setup();
    const p = setup({ epic: async () => epic(), projects: async () => [web] });
    await user.click(await p.findByRole("button", { name: "Start building" }));
    expect(p.getByRole("link", { name: "Keep a project for shop" })).toHaveAttribute("href", "#/setup?section=repos&add=shop");
  });

  it("plans one run from each repo's own kept project when no project holds both", async () => {
    const user = userEvent.setup();
    const webNext: Project = { name: "web-next", options: { GitHubRepo: "acme/web", Repo: "/src/web-next" } };
    const buildEpic = vi.fn(async () => epic({ stage: "building", can_build: false, planning: true }));
    const p = setup({ epic: async () => epic({ repos: ["shop", "web"] }), projects: async () => [web, shop, webNext], buildEpic });
    await user.click(await p.findByRole("button", { name: "Start building" }));
    const form = p.getByRole("form", { name: "Build options" });
    expect(within(form).getByLabelText("Project for shop")).toHaveValue("shop");
    const forWeb = within(form).getByLabelText("Project for web");
    expect(within(forWeb).getAllByRole("option").map((o) => o.textContent)).toEqual(["web", "web-next"]);
    expect(forWeb).toHaveValue("web");
    await user.selectOptions(forWeb, "web-next");
    await user.click(within(form).getByRole("button", { name: "Save and make the plan" }));
    expect(buildEpic).toHaveBeenCalledWith("SHOP-100", {
      repos: [
        { repo: "shop", project: "shop" },
        { repo: "web", project: "web-next" },
      ],
      builders: 6,
      usage_max: 0.93,
      weekly_cap: 0.95,
    });
  });

  it("offers a project holding every repo of the epic first, and plans from it alone", async () => {
    const user = userEvent.setup();
    const storefront: Project = {
      name: "storefront",
      options: { GitHubRepo: "acme/shop", Repo: "/src/shop", OtherRepos: [{ GitHubRepo: "acme/web", Repo: "/src/web" }] },
    };
    const buildEpic = vi.fn(async () => epic({ stage: "building", can_build: false, planning: true }));
    const p = setup({ epic: async () => epic({ repos: ["shop", "web"] }), projects: async () => [web, shop, storefront], buildEpic });
    await user.click(await p.findByRole("button", { name: "Start building" }));
    const form = p.getByRole("form", { name: "Build options" });
    const forShop = within(form).getByLabelText("Project for shop");
    expect(within(forShop).getAllByRole("option").map((o) => o.textContent)).toEqual(["storefront", "shop"]);
    expect(forShop).toHaveValue("storefront");
    expect(within(form).getByLabelText("Project for web")).toHaveValue("storefront");
    await user.click(within(form).getByRole("button", { name: "Save and make the plan" }));
    expect(buildEpic).toHaveBeenCalledWith("SHOP-100", { project: "storefront", builders: 6, usage_max: 0.93, weekly_cap: 0.95 });
  });

  it("keeps Plan disabled while a repo has no kept project, naming it with a link to keep one", async () => {
    const user = userEvent.setup();
    const p = setup({ epic: async () => epic({ repos: ["shop", "web"] }), projects: async () => [shop] });
    await user.click(await p.findByRole("button", { name: "Start building" }));
    const form = p.getByRole("form", { name: "Build options" });
    expect(within(form).getByLabelText("Project for shop")).toHaveValue("shop");
    expect(within(form).queryByLabelText("Project for web")).not.toBeInTheDocument();
    expect(within(form).getByText(/No kept project holds web/)).toBeInTheDocument();
    expect(within(form).getByRole("link", { name: "Keep a project for web" })).toHaveAttribute("href", "#/setup?section=repos&add=web");
    expect(within(form).queryByRole("link", { name: "Keep a project for shop" })).not.toBeInTheDocument();
    expect(within(form).getByRole("button", { name: "Save and make the plan" })).toBeDisabled();
    expect(within(form).getByRole("status", { name: "Why Plan is off" })).toHaveTextContent("Save and make the plan stays off until web has a kept project");
  });

  it("shows which project each repo's options came from", async () => {
    const kept = {
      project: "",
      repos: [
        { repo: "shop", project: "shop" },
        { repo: "web", project: "web-next" },
      ],
      builders: 6,
      usage_max: 0.93,
      weekly_cap: 0.95,
    };
    const p = setup({ epic: async () => epic({ repos: ["shop", "web"], can_build: false, build_run: 12, build_run_state: "running", build_options: kept }) });
    const from = await p.findByRole("list", { name: "Options from" });
    expect(within(from).getAllByRole("listitem").map((li) => li.textContent)).toEqual(["shop: project shop", "web: project web-next"]);
  });

  it("shows the one project an epic builds from", async () => {
    const kept = { project: "storefront", builders: 6, usage_max: 0.93, weekly_cap: 0.95 };
    const p = setup({ epic: async () => epic({ repos: ["shop", "web"], can_build: false, build_run: 12, build_run_state: "running", build_options: kept }) });
    const from = await p.findByRole("list", { name: "Options from" });
    expect(within(from).getAllByRole("listitem").map((li) => li.textContent)).toEqual(["shop: project storefront", "web: project storefront"]);
  });

  it("plans later tickets as Build N new tickets with the kept options, asking nothing", async () => {
    const user = userEvent.setup();
    const kept = { project: "shop", builders: 6, usage_max: 0.93, weekly_cap: 0.95 };
    const buildEpic = vi.fn(async () => epic({ stage: "building", can_build: false, planning: true }));
    const p = setup({ epic: async () => epic({ to_build: ["SHOP-4"], build_run: 12, build_run_state: "finished", build_options: kept }), buildEpic });
    expect(p.queryByRole("button", { name: "Start building" })).not.toBeInTheDocument();
    await user.click(await p.findByRole("button", { name: "Build 1 new ticket" }));
    expect(p.queryByRole("form", { name: "Build options" })).not.toBeInTheDocument();
    expect(buildEpic).toHaveBeenCalledWith("SHOP-100", {});
  });

  it("offers a stopped run's tickets again when it cannot be continued, saying why", async () => {
    const user = userEvent.setup();
    const kept = { project: "shop", builders: 6, usage_max: 0.93, weekly_cap: 0.95 };
    const buildEpic = vi.fn(async () => epic({ stage: "building", can_build: false, planning: true }));
    const why = "run 3 is stopped and cannot be continued (an older afm started it without keeping its options), so its tickets not done are offered to build again";
    const p = setup({
      epic: async () =>
        epic({ to_build: ["SHOP-2", "SHOP-3"], build_run: 3, build_run_state: "stopped", build_options: kept, freed_runs: [3], offered_again: why }),
      buildEpic,
    });
    expect(await p.findByRole("status", { name: "Stage" })).toHaveTextContent("Run 3 is stopped and cannot be continued");
    await user.click(p.getByRole("button", { name: "Build 2 tickets again" }));
    expect(buildEpic).toHaveBeenCalledWith("SHOP-100", {});
  });

  it("says a stopped run that can be continued is to be continued", async () => {
    const p = setup({ epic: async () => epic({ stage: "building", can_build: false, to_build: [], build_run: 3, build_run_state: "stopped" }) });
    expect(await p.findByRole("status", { name: "Stage" })).toHaveTextContent("Run 3 is stopped; continue it on its page");
  });

  it("reads built once every ticket is done, and the badge says following stopped and why", async () => {
    const user = userEvent.setup();
    const restartEpic = vi.fn(async () => epic());
    const p = setup({
      epic: async () =>
        epic({ stage: "built", built: 3, can_build: false, to_build: [], stopped_at: "2026-12-02T09:00:00Z", stop_reason: "every ticket of SHOP-100 is done (3 of 3)" }),
      restartEpic,
    });
    const stages = await p.findByRole("list", { name: "Stages" });
    expect(within(stages).getByText("built")).toHaveAttribute("aria-current", "step");
    expect(p.getByRole("status", { name: "PRD" })).toHaveTextContent("PRD no longer watched: every ticket of SHOP-100 is done (3 of 3)");
    await user.click(p.getByRole("button", { name: "Follow the PRD again" }));
    expect(restartEpic).toHaveBeenCalledWith("SHOP-100");
  });

  it("shows why the last plan or start failed", async () => {
    const p = setup({ epic: async () => epic({ build_error: "start run 12: the plan was made with other tools" }) });
    expect(await p.findByRole("alert")).toHaveTextContent("start run 12: the plan was made with other tools");
  });
});
