import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import { ApiError } from "@/api/client";
import type { PlanTicket, PlanView } from "@/api/types";
import { fakeClient } from "@/test/client";

const ticket = (t: Partial<PlanTicket> & { key: string }): PlanTicket => ({
  role: "neither",
  ready: true,
  depends_on: [],
  builds_on: [],
  produces: [],
  consumes: [],
  waits_for_tickets: [],
  waits_for_contracts: [],
  builds_on_base: [],
  ...t,
});

// A plan waiting for approval, shaped as GET /runs/5/plan answers.
const waiting: PlanView = {
  run: { id: 5, epic: "Billing", state: "planned", repo: "acme/billing" },
  state: "waiting",
  created_at: "2026-11-28T09:00:00Z",
  surfaces: [
    { name: "invoice-api", paths: ["api/invoice/**"], contract: "docs/invoice.md", owner: "DEV-50" },
    { name: "migrations", paths: ["db/migrations/**"], additive: true },
  ],
  surfaces_from: "file",
  surface_map: ".afm/surfaces/billing.toml",
  tickets: [
    ticket({ key: "DEV-50", title: "Invoice API", role: "producer", size: "S", produces: ["invoice-api"] }),
    ticket({ key: "DEV-52", title: "Refund API", role: "producer", produces: ["invoice-api"] }),
    ticket({ key: "DEV-51", title: "Invoice page", role: "consumer", ready: false, consumes: ["invoice-api"], waits_for_contracts: ["invoice-api"] }),
  ],
  conflict_sets: [{ surface: "invoice-api", tickets: ["DEV-50", "DEV-52"] }],
  held: [{ ticket: "DEV-53", reason: "which tax rule applies?" }],
  decisions: [
    { id: 1, kind: "plan", question: "Who owns invoice-api?", answer: "DEV-50", reason: "it lands first and the others build on it", tickets: ["DEV-50"], at: "" },
  ],
};

function setup(over: Parameters<typeof fakeClient>[0] = {}) {
  const client = fakeClient({ runPlan: vi.fn(async () => waiting), ...over });
  window.location.hash = "#/needs?plan=5";
  render(<App client={client} events={() => () => {}} />);
  return client;
}

const section = (name: string) => screen.findByRole("region", { name });

// The plan opens in Needs you's side panel, beside its items.
const panel = async () => within(await screen.findByRole("dialog", { name: "Run 5's plan" }));

describe("plan page", () => {
  it("heads the page with the run, its epic and where the plan stands", async () => {
    setup();
    expect(await screen.findByRole("heading", { level: 1, name: "Plan for run 5 · Billing" })).toBeInTheDocument();
    expect(screen.getByText("Waiting for approval")).toBeInTheDocument();
    expect(within(screen.getByRole("navigation", { name: "Main" })).getByRole("link", { name: /^Needs you/ })).toHaveAttribute("aria-current", "page");
  });

  it("lists the tickets in build order with the surfaces each produces and consumes", async () => {
    setup();
    const table = within(await section("Tickets in build order")).getByRole("table");
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows.map((r) => within(r).getAllByRole("cell")[0]?.textContent)).toEqual(["1", "2", "3"]);
    expect(within(table).getAllByRole("link").map((a) => a.textContent)).toEqual(["DEV-50", "DEV-52", "DEV-51"]);
    expect(within(table).getByRole("link", { name: "DEV-50" })).toHaveAttribute("href", "#/work?ticket=DEV-50&run=5");
    expect(rows[0]).toHaveTextContent("Invoice API");
    expect(rows[0]).toHaveTextContent("Produces invoice-api");
    expect(rows[2]).toHaveTextContent("Consumes invoice-api");
    expect(rows[2]).toHaveTextContent("Waits for the invoice-api contract");
  });

  it("says a ticket that builds on another waits for it to merge", async () => {
    const plan = { ...waiting, tickets: [...waiting.tickets, ticket({ key: "DEV-54", ready: false, builds_on: ["DEV-50"], waits_for_tickets: ["DEV-50"] })] };
    setup({ runPlan: vi.fn(async () => plan) });
    const table = within(await section("Tickets in build order")).getByRole("table");
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows[3]).toHaveTextContent("Builds on DEV-50");
    expect(rows[3]).toHaveTextContent("Waits for DEV-50 to merge");
  });

  it("explains each wait in the server's plain words: which ticket, which surface and what kind", async () => {
    const conflict = "Never builds at the same time as DEV-52: they share the surface invoice-api (a conflict set)";
    const contract = "Waits for the invoice-api contract, which DEV-50 or DEV-52 writes (a contract)";
    const blocker = "Waits for DEV-50 to merge: it builds on DEV-50's code (a blocker)";
    const plan = {
      ...waiting,
      tickets: [
        ticket({ key: "DEV-50", produces: ["invoice-api"], waits: [conflict] }),
        ticket({ key: "DEV-51", ready: false, consumes: ["invoice-api"], waits_for_contracts: ["invoice-api"], builds_on: ["DEV-50"], waits_for_tickets: ["DEV-50"], waits: [contract, blocker] }),
      ],
    };
    setup({ runPlan: vi.fn(async () => plan) });
    const table = within(await section("Tickets in build order")).getByRole("table");
    const rows = within(table).getAllByRole("row").slice(1);
    const items = (i: number) => Array.from(rows[i]?.querySelectorAll("li") ?? [], (li) => li.textContent);
    expect(items(0)).toEqual(["Produces invoice-api", conflict]);
    expect(items(1)).toEqual(["Consumes invoice-api", "Builds on DEV-50", contract, blocker]);
  });

  it("shows the conflict sets, held tickets and the surface map", async () => {
    setup();
    expect(await section("Conflict sets")).toHaveTextContent("invoice-api: DEV-50, DEV-52");
    expect(await section("Held for a person")).toHaveTextContent("DEV-53: which tax rule applies?");
    const map = await section("Surface map");
    expect(map).toHaveTextContent("From the surface map kept for these tickets, .afm/surfaces/billing.toml.");
    const rows = within(map).getAllByRole("row").slice(1);
    expect(rows[0]).toHaveTextContent("invoice-api");
    expect(rows[0]).toHaveTextContent("api/invoice/**");
    expect(rows[0]).toHaveTextContent("docs/invoice.md");
    expect(rows[1]).toHaveTextContent("Additive");
  });

  it("shows a plan of picked tickets: each ticket's project and those left out with why", async () => {
    setup({
      runPlan: async () => ({
        ...waiting,
        tickets: [ticket({ key: "OPS-9", title: "Totals page", project: "Ops" })],
        picked: ["OPS-9", "DEV-60"],
        left_out: [{ ticket: "DEV-60", reason: 'it is in "In Progress", not "Todo"' }],
      }),
    });
    const left = await section("Left out of the picked tickets");
    expect(left).toHaveTextContent("Picked: OPS-9, DEV-60");
    expect(left).toHaveTextContent('DEV-60: it is in "In Progress", not "Todo"');
    expect(within(await section("Tickets in build order")).getByRole("table")).toHaveTextContent("Project Ops");
  });

  it("shows no left-out section for a project's plan", async () => {
    setup();
    await section("Tickets in build order");
    expect(screen.queryByRole("region", { name: "Left out of the picked tickets" })).not.toBeInTheDocument();
  });

  it("flags tickets that write contracts for each other, saying which afm starts first", async () => {
    const cycle =
      "DEV-50 and DEV-52 write contracts for each other: DEV-50 uses refund-api, which DEV-52 writes, and DEV-52 uses invoice-api, which DEV-50 writes; " +
      "afm starts DEV-50 first, as it is earliest in build order: it writes its own contract, which the others wait for";
    setup({ runPlan: vi.fn(async () => ({ ...waiting, contract_cycles: [cycle] })) });
    const flagged = await section("Contract cycles");
    expect(flagged).toHaveTextContent("afm starts the ticket named in each first");
    expect(flagged).toHaveTextContent(cycle);
  });

  it("shows no contract cycles section for a plan without one", async () => {
    setup();
    await section("Tickets in build order");
    expect(screen.queryByRole("region", { name: "Contract cycles" })).not.toBeInTheDocument();
  });

  it("lists each tracker link afm wrote for the plan's order, and each tracker link the order disagrees with", async () => {
    const disagree =
      "The plan has DEV-6 wait for DEV-5 (DEV-6 builds on DEV-5's code), but the tracker has DEV-6 blocks DEV-5; afm left the tracker link as it is";
    setup({
      runPlan: vi.fn(async () => ({
        ...waiting,
        order_links: [
          { link: "DEV-50 blocks DEV-51", why: "DEV-51 uses the invoice-api contract, which DEV-50 writes" },
          { link: "DEV-52 blocks DEV-54", why: "DEV-54 builds on DEV-52's code", error: "HTTP 500" },
        ],
        order_disagrees: [disagree],
      })),
    });
    const links = await section("Tracker links for the order");
    expect(links).toHaveTextContent("DEV-50 blocks DEV-51: DEV-51 uses the invoice-api contract, which DEV-50 writes");
    expect(links).toHaveTextContent("DEV-52 blocks DEV-54: not written (HTTP 500); DEV-54 builds on DEV-52's code");
    expect(links).toHaveTextContent(disagree);
  });

  it("shows no tracker links section for a plan that wrote none", async () => {
    setup();
    await section("Tickets in build order");
    expect(screen.queryByRole("region", { name: "Tracker links for the order" })).not.toBeInTheDocument();
  });

  it("lists the builder's added commands, marking the risky ones with why", async () => {
    setup({
      runPlan: async () => ({
        ...waiting,
        run: {
          ...waiting.run,
          builder_allow: ["Bash(npm ci)", "Bash(npx *)"],
          builder_risks: { "Bash(npx *)": "can fetch a package and run it, through npx" },
        },
      }),
    });
    const rows = within(await section("Builders may also run")).getAllByRole("listitem");
    expect(rows[0]).toHaveTextContent("Bash(npm ci)");
    expect(rows[0]).not.toHaveTextContent("Risky");
    expect(rows[1]).toHaveTextContent("Bash(npx *)");
    expect(rows[1]).toHaveTextContent("Risky: can fetch a package and run it, through npx");
  });

  it("lists the commands each repo's recipe refuses its builders and QA", async () => {
    setup({
      runPlan: async () => ({
        ...waiting,
        builder_deny: { "o/devops-tf": ["Bash(make plan*)", "Bash(make apply*)"], "o/gitops": ["Bash(aws *)"] },
      }),
    });
    const rows = within(await section("Builders and QA may never run")).getAllByRole("listitem");
    expect(rows[0]).toHaveTextContent("o/devops-tf");
    expect(rows[0]).toHaveTextContent("Bash(make plan*), Bash(make apply*)");
    expect(rows[1]).toHaveTextContent("o/gitops");
    expect(rows[1]).toHaveTextContent("Bash(aws *)");
  });

  it("shows no refused commands section when no recipe refuses any", async () => {
    setup();
    await section("Tickets in build order");
    expect(screen.queryByRole("region", { name: "Builders and QA may never run" })).not.toBeInTheDocument();
  });

  it("shows no builder commands section when the plan adds none", async () => {
    setup();
    await section("Tickets in build order");
    expect(screen.queryByRole("region", { name: "Builders may also run" })).not.toBeInTheDocument();
  });

  it("shows each architect decision with its reasons", async () => {
    setup();
    const ds = await section("Architect decisions");
    expect(ds).toHaveTextContent("Who owns invoice-api?");
    expect(ds).toHaveTextContent("DEV-50");
    expect(ds).toHaveTextContent("it lands first and the others build on it");
  });

  it("approves the plan, which starts its run, and links the run", async () => {
    const user = userEvent.setup();
    const approvePlan = vi.fn(async (): Promise<PlanView> => ({
      ...waiting,
      run: { ...waiting.run, state: "running" },
      state: "approved",
      approved_by: "afm ui",
      approved_at: "2026-11-28T10:00:00Z",
    }));
    setup({ approvePlan });
    await user.click(await screen.findByRole("button", { name: "Approve" }));
    expect(approvePlan).toHaveBeenCalledWith(5);
    const plan = await panel();
    expect(await plan.findByText("Approved")).toBeInTheDocument();
    expect(plan.getByRole("status")).toHaveTextContent("Approved. Run 5 is building.");
    expect(plan.getByRole("link", { name: "Run 5 is building" })).toHaveAttribute("href", "#/work?run=5");
    expect(screen.queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
  });

  // A plan chained on shared new design shows the proposed
  // foundation with both shapes, and is approved with it or without it.
  const foundation = {
    title: "Worker machines: the machine record as a fixed contract",
    criteria: ["type Machine exists, with tests"],
    reason: "all three design the machine record",
    tickets: ["DEV-50", "DEV-51", "DEV-52"],
    surfaces: ["invoice-api"],
    builds_on: "Builds on {foundation} and only adds.",
    planned: { tickets: 3, chain: ["DEV-50", "DEV-52", "DEV-51"], peak: 1 },
    with_split: { tickets: 4, chain: ["{foundation}", "DEV-50"], peak: 3 },
    planned_text: "3 in a row, 1 builder at a time",
    with_split_text: "foundation first, then 3 at once",
  };

  it("shows a proposed foundation beside the plan as planned and approves it with the split", async () => {
    const user = userEvent.setup();
    const approvePlan = vi.fn(async (): Promise<PlanView> => ({
      ...waiting,
      state: "approved",
      approved_by: "afm ui",
      foundation: { ...foundation, decision: "accepted", key: "DEV-60" },
    }));
    setup({ runPlan: vi.fn(async () => ({ ...waiting, foundation })), approvePlan });
    const card = within(await screen.findByLabelText("Proposed foundation"));
    expect(card.getByText("3 in a row, 1 builder at a time")).toBeInTheDocument();
    expect(card.getByText("foundation first, then 3 at once")).toBeInTheDocument();
    expect(card.getByText("type Machine exists, with tests")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Approve with the foundation" }));
    expect(approvePlan).toHaveBeenCalledWith(5, "with");
    expect(await (await panel()).findByRole("status")).toHaveTextContent("Approved with the foundation DEV-60 split out");
  });

  it("approves a plan proposing a foundation as planned", async () => {
    const user = userEvent.setup();
    const approvePlan = vi.fn(async (): Promise<PlanView> => ({ ...waiting, state: "approved", foundation: { ...foundation, decision: "declined" } }));
    setup({ runPlan: vi.fn(async () => ({ ...waiting, foundation })), approvePlan });
    await user.click(await screen.findByRole("button", { name: "Approve as planned" }));
    expect(approvePlan).toHaveBeenCalledWith(5, "without");
    expect(await screen.findByText(/Foundation declined at approval/)).toBeInTheDocument();
  });

  it("says why a long chain stands", async () => {
    setup({ runPlan: vi.fn(async () => ({ ...waiting, chain_stands: "its chain comes from blockers the tickets already state" })) });
    expect(await screen.findByText(/Its chain stands: its chain comes from blockers/)).toBeInTheDocument();
  });

  it("says afm run starts a plan approved without starting", async () => {
    const user = userEvent.setup();
    const approvePlan = vi.fn(async (): Promise<PlanView> => ({ ...waiting, state: "approved", approved_by: "afm ui", approved_at: "2026-11-28T10:00:00Z" }));
    setup({ approvePlan });
    await user.click(await screen.findByRole("button", { name: "Approve" }));
    expect(await (await panel()).findByRole("status")).toHaveTextContent("Approved. afm run starts its run.");
    expect(screen.queryByRole("link", { name: /is building/ })).not.toBeInTheDocument();
  });

  it("rejects the plan with a reason", async () => {
    const user = userEvent.setup();
    const rejectPlan = vi.fn(async (_run: number, reason: string): Promise<PlanView> => ({
      ...waiting,
      state: "rejected",
      rejected_by: "afm ui",
      reject_reason: reason,
    }));
    setup({ rejectPlan });
    await user.click(await screen.findByRole("button", { name: "Reject" }));
    await user.type(screen.getByRole("textbox", { name: "Why reject it? (optional)" }), "split DEV-51 first");
    await user.click(screen.getByRole("button", { name: "Reject plan" }));
    expect(rejectPlan).toHaveBeenCalledWith(5, "split DEV-51 first");
    expect(await screen.findByText("Rejected")).toBeInTheDocument();
    expect(screen.getByText(/split DEV-51 first/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
  });

  it("dismisses the plan, which then reads superseded", async () => {
    const user = userEvent.setup();
    const why = "dismissed by afm ui";
    const dismissPlan = vi.fn(async (): Promise<PlanView> => ({
      ...waiting,
      state: "superseded",
      superseded: why,
      timeline: [{ at: "2026-12-04T09:00:00Z", kind: "plan_superseded", text: why }],
    }));
    setup({ dismissPlan });
    await user.click(await screen.findByRole("button", { name: "Dismiss" }));
    expect(dismissPlan).toHaveBeenCalledWith(5);
    expect(await screen.findByText("Superseded")).toBeInTheDocument();
    expect(screen.getByText(new RegExp(`Superseded: ${why}`))).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Dismiss" })).not.toBeInTheDocument();
  });

  it("offers no decision on a plan that waits no more", async () => {
    setup({ runPlan: async () => ({ ...waiting, state: "approved", approved_by: "ann", approved_at: "2026-11-28T10:00:00Z" }) });
    expect(await screen.findByText("Approved")).toBeInTheDocument();
    expect(screen.getByText(/by ann/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Reject" })).not.toBeInTheDocument();
  });

  it("shows a superseded plan with why, and its timeline, offering no decision", async () => {
    const why = "replaced by run 7's plan";
    setup({
      runPlan: async () => ({
        ...waiting,
        state: "superseded",
        superseded: why,
        timeline: [{ at: "2026-11-29T09:00:00Z", kind: "plan_superseded", text: why }],
      }),
    });
    expect(await screen.findByText("Superseded")).toBeInTheDocument();
    expect(screen.getByText(new RegExp(`Superseded: ${why}`))).toBeInTheDocument();
    const steps = await section("Timeline");
    expect(within(steps).getByText(/^Plan superseded:/)).toHaveTextContent(why);
    expect(screen.queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
  });

  it("says why afm refused the approval", async () => {
    const user = userEvent.setup();
    setup({ approvePlan: async () => Promise.reject(new ApiError(409, "the plan for run 5 is replaced")) });
    await user.click(await screen.findByRole("button", { name: "Approve" }));
    expect(await (await panel()).findByRole("alert")).toHaveTextContent("the plan for run 5 is replaced");
  });

  it("shows each ticket's repo and why, and moves a ticket to another repo before approving", async () => {
    const user = userEvent.setup();
    const multi: PlanView = {
      ...waiting,
      repos: ["o/api", "o/web"],
      tickets: [ticket({ key: "DEV-50", title: "Invoice API", repo: "o/api", repo_why: "names api/invoice, which only o/api has" })],
      held: [{ ticket: "DEV-53", reason: "the architect could not tell which repo it is built in" }],
    };
    const moved: PlanView = { ...multi, tickets: [ticket({ key: "DEV-50", title: "Invoice API", repo: "o/web", repo_why: "set by afm ui" })] };
    const movePlanTicket = vi.fn(async () => moved);
    setup({ runPlan: vi.fn(async () => multi), movePlanTicket });
    const table = within(await section("Tickets in build order")).getByRole("table");
    const row = within(table).getAllByRole("row")[1];
    expect(row).toHaveTextContent("names api/invoice, which only o/api has");
    await user.selectOptions(within(table).getByRole("combobox", { name: "Repo of DEV-50" }), "o/web");
    expect(movePlanTicket).toHaveBeenCalledWith(5, "DEV-50", "o/web");
    expect(await within(table).findByText("set by afm ui")).toBeInTheDocument();
    expect(await (await panel()).findByRole("status")).toHaveTextContent("DEV-50 is now built in o/web; its surfaces were classified again there.");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    // A ticket held for its repo is placed from the held list.
    const held = await section("Held for a person");
    await user.selectOptions(within(held).getByRole("combobox", { name: "Repo of DEV-53" }), "o/api");
    expect(movePlanTicket).toHaveBeenCalledWith(5, "DEV-53", "o/api");
  });

  it("shows which kept project each repo's options came from", async () => {
    setup({ runPlan: vi.fn(async () => ({ ...waiting, repos: ["o/api", "o/web"], repo_projects: { "o/api": "api", "o/web": "web-next" } })) });
    const from = await screen.findByRole("list", { name: "Options from" });
    expect(within(from).getAllByRole("listitem").map((li) => li.textContent)).toEqual(["o/api: project api", "o/web: project web-next"]);
  });

  it("offers no repo choice in a plan of one repo", async () => {
    setup();
    await section("Tickets in build order");
    expect(screen.queryByRole("combobox", { name: /^Repo of/ })).not.toBeInTheDocument();
  });

  it("shows a plan being made live: tickets planned of the total, how long, what the architect asks and each decision", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const started = new Date(Date.now() - 4 * 60_000).toISOString();
      const planning = (planned: number): PlanView => ({
        ...waiting,
        state: "planning",
        created_at: started,
        surfaces: [],
        tickets: [],
        conflict_sets: [],
        held: [],
        decisions: [],
        progress: {
          planned,
          total: 25,
          question: `How does DEV-${60 + planned} relate to each shared surface?`,
          started_at: started,
          tickets: Array.from({ length: planned }, (_, i) => ({
            key: `DEV-${60 + i}`,
            produces: i === 0 ? ["invoice-api"] : [],
            consumes: i === 0 ? [] : ["invoice-api"],
            size: "M",
            builds_on: i === 0 ? [] : ["DEV-60"],
            at: started,
          })),
        },
      });
      let calls = 0;
      const runPlan = vi.fn(async () => planning(++calls === 1 ? 11 : 12));
      setup({ runPlan });
      const progress = await section("Planning progress");
      expect(screen.getByText("Planning")).toBeInTheDocument();
      expect(progress).toHaveTextContent("Planning, 11 of 25 tickets");
      expect(progress).toHaveTextContent("for 4 min");
      expect(progress).toHaveTextContent("Asking: How does DEV-71 relate to each shared surface?");
      const rows = within(within(progress).getByRole("table")).getAllByRole("row").slice(1);
      expect(rows).toHaveLength(11);
      expect(rows[0]).toHaveTextContent("DEV-60");
      expect(rows[0]).toHaveTextContent("Produces invoice-api");
      expect(rows[1]).toHaveTextContent("Consumes invoice-api");
      expect(rows[1]).toHaveTextContent("Builds on DEV-60");
      expect(screen.queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
      await act(async () => {
        await vi.advanceTimersByTimeAsync(5_000);
      });
      expect(await within(progress).findByText(/Planning, 12 of 25 tickets/)).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("shows a failed plan with its error, not as not found", async () => {
    const failed: PlanView = {
      ...waiting,
      state: "failed",
      error: "architect turn: usage cap reached",
      surfaces: [],
      tickets: [],
      conflict_sets: [],
      held: [],
      decisions: [],
      progress: { planned: 3, total: 25, started_at: waiting.created_at, tickets: [] },
    };
    setup({ runPlan: async () => failed });
    expect(await (await panel()).findByRole("alert")).toHaveTextContent("The plan failed after 3 of 25 tickets: architect turn: usage cap reached");
    expect(screen.getByText("Failed")).toBeInTheDocument();
  });

  it("says when the run has no plan", async () => {
    setup({ runPlan: async () => Promise.reject(new ApiError(404, "get plan of run 5: not found")) });
    expect(await (await panel()).findByRole("alert")).toHaveTextContent("get plan of run 5: not found");
  });
});
