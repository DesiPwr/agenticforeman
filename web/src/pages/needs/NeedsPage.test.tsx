import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import { ApiError, type ApiClient } from "@/api/client";
import type { Epic, Feed, FeedAction, FeedItem, HomeEpic, PlanView } from "@/api/types";
import { mergeAhead } from "@/api/mergeAhead";
import { startWork } from "@/api/startWork";
import { fakeClient } from "@/test/client";

// Merge ahead of order goes to the ticket's own merge, not the feed, and
// + Start work to POST /start, which picks the server.
vi.mock("@/api/mergeAhead", () => ({ mergeAhead: vi.fn() }));
vi.mock("@/api/startWork", () => ({ startWork: vi.fn() }));

// The fixtures are shaped as GET /feed writes them
// (docs/contracts/operator-feed.md).
const since = new Date(Date.now() - 3 * 3600_000).toISOString();

function item(over: Partial<FeedItem>): FeedItem {
  return { id: "x:1", server: "", kind: "held", title: "T", why: "why", unblocks: 0, details: "", options: [], typed: false, ...over };
}

const decision = item({
  id: "decision:12",
  kind: "decision",
  run: 4,
  ticket: "DEV-4",
  decision: 12,
  title: "Which schema?",
  why: "afm asks a person to decide; it holds DEV-4",
  unblocks: 3,
  since,
  details: "Which schema?\n  1. orders\n  2. billing",
  typed: true,
  options: [
    { id: "1", label: "orders", text: "optional", undo: true },
    { id: "2", label: "billing", recommended: true, why: "the criteria say so", text: "optional", undo: true },
  ],
});

const question = item({
  id: "question:7",
  kind: "question",
  run: 4,
  ticket: "DEV-3",
  title: "which db?",
  why: "builder-DEV-3 asks you",
  unblocks: 1,
  typed: true,
  options: [{ id: "reply", label: "Reply", text: "required", undo: true }],
});

const plan = item({
  id: "plan:9",
  kind: "plan",
  run: 9,
  title: "Approve run 9's plan (Next, 3 tickets)",
  why: "the run starts only once a person approves its plan",
  unblocks: 3,
  options: [
    { id: "approve", label: "Approve", recommended: true, why: "afm's architect made it", text: "", undo: true },
    { id: "reject", label: "Reject", text: "required", undo: true },
    { id: "dismiss", label: "Dismiss", text: "required", undo: true },
  ],
  typed: true,
});

const merge = item({
  id: "merge:4:DEV-31",
  kind: "merge",
  run: 4,
  ticket: "DEV-31",
  pr: 10,
  url: "https://github.com/acme/widgets/pull/10",
  title: "Merge DEV-31: pull request #10",
  why: "its pull request is ready to merge; afm never merges on its own",
  unblocks: 1,
  options: [{ id: "merge", label: "Merge", recommended: true, text: "", undo: false }],
});

const circular = item({
  id: "circular:4:DEV-28",
  kind: "circular",
  run: 4,
  ticket: "DEV-28",
  pr: 8,
  title: "DEV-28's pull request #8 needs a person",
  why: "a circular wait",
  details: "circular wait: merge DEV-28 first (afm merge DEV-28 --ahead-of-order \"<why>\")",
});

const review = item({
  id: "review:3:DEV-102",
  kind: "review",
  run: 3,
  ticket: "DEV-102",
  pr: 102,
  title: "Get DEV-102's pull request #102 approved",
  why: "its pull request waits on a person's approval",
  unblocks: 1,
  typed: true,
  options: [{ id: "ask", label: "Ask someone to approve it", text: "required", undo: false }],
});

const held = item({
  id: "held:1:DEV-4",
  kind: "held",
  run: 1,
  ticket: "DEV-4",
  title: "DEV-4 is held",
  why: "held for a product call",
  unblocks: 1,
  typed: true,
  options: [
    { id: "resume", label: "Resume", text: "optional", undo: true },
    { id: "dismiss", label: "Dismiss", why: "leaves the ticket as it is", text: "required", undo: true },
  ],
});

const unknown = item({ id: "new:1", kind: "some_new_kind", title: "Something new", why: "a new reason", details: "more about it", server: "team" });

// planOf is a run's plan waiting for approval, as GET /runs/{run}/plan
// answers, with nothing in it.
function planOf(run: number): PlanView {
  return {
    run: { id: run, epic: "Billing", state: "planned" },
    state: "waiting",
    created_at: "2026-12-12T09:00:00Z",
    surfaces: [],
    tickets: [],
    conflict_sets: [],
    held: [],
    decisions: [],
  };
}

function feedOf(items: FeedItem[], over: Partial<Feed> = {}): Feed {
  return { items, merging: [], resolved: [], undo_seconds: 10, ...over };
}

const noEvents = () => () => {};

function setup(over: Partial<ApiClient> = {}, hash = "") {
  const user = userEvent.setup();
  window.location.hash = hash;
  const client = fakeClient(over);
  render(<App client={client} events={noEvents} />);
  return { user, client };
}

const list = () => screen.findByRole("list", { name: "Waiting on you" });

async function rows(): Promise<HTMLElement[]> {
  return within(await list()).getAllByRole("listitem");
}

async function open(user: ReturnType<typeof userEvent.setup>, name: RegExp) {
  await user.click(within(await list()).getByRole("button", { name }));
  return screen.getByRole("region", { name: new RegExp(`^Details: ${name.source.replace(/^\^/, "")}`) });
}

describe("Needs you", () => {
  it("is the first screen and the first menu entry, its heading counting the items, the menu showing the count", async () => {
    setup({ feed: async () => feedOf([decision, question, plan]) });
    expect(await screen.findByRole("heading", { level: 1, name: "3 things need you" })).toBeInTheDocument();
    const menu = screen.getByRole("navigation", { name: "Main" });
    const first = within(menu).getAllByRole("link")[0];
    expect(first).toHaveAttribute("href", "#/needs");
    expect(first).toHaveAttribute("aria-current", "page");
    expect(first).toHaveAccessibleName("Needs you, 3 items");
  });

  it("shows each item's kind, title, why, what it unblocks, how long it has waited and its server, a kind it does not know too", async () => {
    setup({ feed: async () => feedOf([decision, unknown]) });
    const [d, u] = await rows();
    expect(d).toHaveTextContent("Decision");
    expect(d).toHaveTextContent("Which schema?");
    expect(d).toHaveTextContent("afm asks a person to decide; it holds DEV-4");
    expect(d).toHaveTextContent("Unblocks 3 tickets");
    expect(d).toHaveTextContent("Waiting 3 h");
    expect(d).toHaveTextContent("This server");
    expect(u).toHaveTextContent("some_new_kind");
    expect(u).toHaveTextContent("Something new");
    expect(u).toHaveTextContent("a new reason");
    expect(u).toHaveTextContent("team");
  });

  it("feature 4: renders every kind the inbox had in sections with its options when opened", async () => {
    const { user } = setup({ feed: async () => feedOf([decision, question, plan, merge, circular, review, held, unknown]) });
    for (const [name, buttons] of [
      [/^Get DEV-102's pull request/, ["Ask someone to approve it"]],
      [/^DEV-4 is held/, ["Resume", "Dismiss"]],
      [/^Which schema\?/, ["orders", "billing"]],
      [/^which db\?/, ["Reply"]],
      [/^Approve run 9/, ["Approve", "Reject", "Dismiss"]],
      [/^Merge DEV-31/, ["Merge"]],
      [/^DEV-28's pull request/, ["Merge ahead of order"]],
      [/^Something new/, []],
    ] as const) {
      const region = await open(user, name);
      for (const b of buttons) expect(within(region).getByRole("button", { name: new RegExp(`^${b}`) })).toBeInTheDocument();
    }
    expect(screen.getByRole("region", { name: /^Details: Something new/ })).toHaveTextContent("more about it");
  });

  it("gives a setting that blocks work the button that opens the part of Setup fixing it", async () => {
    const { user } = setup({
      feed: async () =>
        feedOf([
          item({ id: "connection:mcp:jira", kind: "connection", title: "MCP server jira does not answer", details: "not connected\nTurn your VPN on." }),
          item({ id: "setup:Widget registry", kind: "setup", title: "Widget registry is not set up" }),
          item({ id: "unplaced:DEV-70", kind: "unplaced", title: "DEV-70 needs a project for its repo", details: "DEV-70 needs acme/gadgets, which no kept project holds: add one" }),
          item({ id: "connection:team", server: "team", kind: "connection", title: "team does not answer" }),
          item({ id: "setup:Registry", server: "team", kind: "setup", title: "Registry is not set up on team" }),
        ]),
      server: async () => ({ name: "studio", version: "v1", ui: true, servers: [{ name: "team", ui: "http://t/" }] }),
    });
    for (const [name, label, href] of [
      [/^MCP server jira does not answer/, "Open Connections", "#/setup?section=connections"],
      [/^Widget registry is not set up/, "Open Setup checks", "#/setup?section=checks"],
      [/^DEV-70 needs a project/, "Add the repo", "#/setup?section=repos&add=acme%2Fgadgets"],
      [/^team does not answer/, "Open Servers", "#/setup?section=capacity"],
      [/^Registry is not set up on team/, "Open Setup checks on team", "http://t/#/setup?section=checks"],
    ] as const) {
      const region = await open(user, name);
      expect(within(region).getByRole("link", { name: label })).toHaveAttribute("href", href);
      expect(region).not.toHaveTextContent("Nothing to do here");
    }
  });

  it("marks the recommended option with afm's reason", async () => {
    const { user } = setup({ feed: async () => feedOf([decision]) });
    const region = await open(user, /^Which schema\?/);
    expect(within(region).getByRole("button", { name: /^billing, recommended/ })).toBeInTheDocument();
    expect(region).toHaveTextContent("Recommended: the criteria say so");
  });

  it("sends a typed answer with the option to the agent that asked, then opens the next item, with Undo while it can be undone", async () => {
    let items = [decision, question];
    const until = new Date(Date.now() + 10_000).toISOString();
    const feedAct = vi.fn(async (): Promise<FeedAction> => {
      items = items.slice(1);
      return { id: "a1", server: "", item: "decision:12", option: "2", state: "pending", undo_until: until, result: "" };
    });
    const feedUndo = vi.fn(async (): Promise<FeedAction> => {
      items = [decision, question];
      return { id: "a1", server: "", item: "decision:12", option: "2", state: "undone", result: "" };
    });
    const { user } = setup({ feed: async () => feedOf(items), feedAct, feedUndo });
    const region = await open(user, /^Which schema\?/);
    await user.type(within(region).getByRole("textbox", { name: /Your answer/ }), "use billing v2");
    await user.click(within(region).getByRole("button", { name: /^billing/ }));
    expect(feedAct).toHaveBeenCalledWith({ server: "", item: "decision:12", option: "2", text: "use billing v2" });
    const bar = await screen.findByRole("status", { name: "Last action" });
    expect(bar).toHaveTextContent("billing: Which schema?");
    expect(await screen.findByRole("heading", { level: 1, name: "1 thing needs you" })).toBeInTheDocument();
    expect(await screen.findByRole("region", { name: /^Details: which db\?/ })).toBeInTheDocument();
    await user.click(within(bar).getByRole("button", { name: "Undo" }));
    expect(feedUndo).toHaveBeenCalledWith("", "a1");
    expect(await screen.findByRole("heading", { level: 1, name: "2 things need you" })).toBeInTheDocument();
    expect(screen.getByRole("status", { name: "Last action" })).toHaveTextContent("Undone");
  });

  it("says when afm could not take an action once its window passed and its item came back", async () => {
    const feedAct = vi.fn(async (): Promise<FeedAction> => ({ id: "a6", server: "", item: question.id, option: "reply", state: "pending", undo_until: new Date(Date.now() + 100).toISOString(), result: "" }));
    const { user } = setup({ feed: async () => feedOf([question]), feedAct });
    const region = await open(user, /^which db\?/);
    await user.type(within(region).getByRole("textbox", { name: /Your answer/ }), "postgres");
    await user.click(within(region).getByRole("button", { name: /^Reply/ }));
    const bar = await screen.findByRole("status", { name: "Last action" });
    await within(bar).findByText(/afm could not take it: Reply: which db\?\. It is back in the list/, undefined, { timeout: 4000 });
    expect(within(bar).queryByRole("button", { name: "Undo" })).toBeNull();
  });

  it("says an action was done once its window passed and its item left", async () => {
    let items = [question];
    const feedAct = vi.fn(async (): Promise<FeedAction> => {
      items = [];
      return { id: "a7", server: "", item: question.id, option: "reply", state: "pending", undo_until: new Date(Date.now() + 100).toISOString(), result: "" };
    });
    const { user } = setup({ feed: async () => feedOf(items), feedAct });
    const region = await open(user, /^which db\?/);
    await user.type(within(region).getByRole("textbox", { name: /Your answer/ }), "postgres");
    await user.click(within(region).getByRole("button", { name: /^Reply/ }));
    const bar = await screen.findByRole("status", { name: "Last action" });
    await within(bar).findByText("Done: Reply: which db?", undefined, { timeout: 4000 });
  });

  it("asks for the typed answer an option requires, and sends a question's reply", async () => {
    const feedAct = vi.fn(async (): Promise<FeedAction> => ({ id: "a2", server: "", item: "question:7", option: "reply", state: "pending", undo_until: new Date(Date.now() + 10_000).toISOString(), result: "" }));
    const { user } = setup({ feed: async () => feedOf([question]), feedAct });
    const region = await open(user, /^which db\?/);
    await user.click(within(region).getByRole("button", { name: /^Reply/ }));
    expect(feedAct).not.toHaveBeenCalled();
    expect(within(region).getByRole("alert")).toHaveTextContent("Write your answer first");
    await user.type(within(region).getByRole("textbox", { name: /Your answer/ }), "postgres");
    await user.click(within(region).getByRole("button", { name: /^Reply/ }));
    expect(feedAct).toHaveBeenCalledWith({ server: "", item: "question:7", option: "reply", text: "postgres" });
  });

  it("feature 5: confirms a merge, which cannot be undone, and offers no Undo after it", async () => {
    const feedAct = vi.fn(async (): Promise<FeedAction> => ({ id: "a3", server: "", item: merge.id, option: "merge", state: "done", result: "merged DEV-31's pull request #10" }));
    const { user } = setup({ feed: async () => feedOf([merge]), feedAct });
    const region = await open(user, /^Merge DEV-31/);
    await user.click(within(region).getByRole("button", { name: /^Merge/ }));
    expect(feedAct).not.toHaveBeenCalled();
    const confirm = within(region).getByRole("alertdialog", { name: "Merge DEV-31: pull request #10?" });
    expect(confirm).toHaveTextContent("This cannot be undone.");
    await user.click(within(confirm).getByRole("button", { name: "Confirm Merge" }));
    expect(feedAct).toHaveBeenCalledWith({ server: "", item: merge.id, option: "merge" });
    const bar = await screen.findByRole("status", { name: "Last action" });
    expect(bar).toHaveTextContent("merged DEV-31's pull request #10");
    expect(within(bar).queryByRole("button", { name: "Undo" })).toBeNull();
  });

  it("feature 20: asks for the login to ask for an approval, confirms it as it cannot be undone, and sends it", async () => {
    const feedAct = vi.fn(async (): Promise<FeedAction> => ({ id: "a8", server: "", item: review.id, option: "ask", state: "done", result: "asked ann to approve DEV-102's pull request" }));
    const { user } = setup({ feed: async () => feedOf([review]), feedAct });
    const region = await open(user, /^Get DEV-102's pull request/);
    await user.click(within(region).getByRole("button", { name: "Ask someone to approve it" }));
    expect(within(region).getByRole("alert")).toHaveTextContent("Write your answer first");
    await user.type(within(region).getByRole("textbox", { name: "Your answer" }), "ann");
    await user.click(within(region).getByRole("button", { name: "Ask someone to approve it" }));
    expect(feedAct).not.toHaveBeenCalled();
    await user.click(within(within(region).getByRole("alertdialog")).getByRole("button", { name: "Confirm Ask someone to approve it" }));
    expect(feedAct).toHaveBeenCalledWith({ server: "", item: review.id, option: "ask", text: "ann" });
    expect(await screen.findByRole("status", { name: "Last action" })).toHaveTextContent("asked ann to approve DEV-102's pull request");
  });

  it("feature 6: dismisses a held ticket with the typed reason, with Undo", async () => {
    const feedAct = vi.fn(async (): Promise<FeedAction> => ({ id: "a9", server: "", item: held.id, option: "dismiss", state: "pending", undo_until: new Date(Date.now() + 10_000).toISOString(), result: "" }));
    const { user } = setup({ feed: async () => feedOf([held]), feedAct });
    const region = await open(user, /^DEV-4 is held/);
    await user.type(within(region).getByRole("textbox", { name: "Your answer" }), "not this release");
    await user.click(within(region).getByRole("button", { name: "Dismiss" }));
    expect(feedAct).toHaveBeenCalledWith({ server: "", item: held.id, option: "dismiss", text: "not this release" });
    const bar = await screen.findByRole("status", { name: "Last action" });
    expect(bar).toHaveTextContent("Dismiss: DEV-4 is held");
    expect(within(bar).getByRole("button", { name: "Undo" })).toBeInTheDocument();
  });

  it("merges a circular wait ahead of its order with the typed why, after a confirm, as afm merge --ahead-of-order does", async () => {
    const feedAct = vi.fn();
    const merged = vi.mocked(mergeAhead);
    merged.mockResolvedValueOnce({ ticket: "DEV-28", run_id: 4, pr: 8, commit: "c8", url: "https://github.com/acme/widgets/pull/8" });
    const { user } = setup({ feed: async () => feedOf([circular]), feedAct });
    const region = await open(user, /^DEV-28's pull request/);
    await user.click(within(region).getByRole("button", { name: "Merge ahead of order" }));
    expect(within(region).getByRole("alert")).toHaveTextContent("Write your answer first");
    await user.type(within(region).getByRole("textbox", { name: "Your answer" }), "DEV-27 needs it first");
    await user.click(within(region).getByRole("button", { name: "Merge ahead of order" }));
    expect(merged).not.toHaveBeenCalled();
    const confirm = within(region).getByRole("alertdialog");
    expect(confirm).toHaveTextContent("This cannot be undone.");
    await user.click(within(confirm).getByRole("button", { name: "Confirm Merge ahead of order" }));
    expect(merged).toHaveBeenCalledWith("DEV-28", 4, "DEV-27 needs it first");
    expect(feedAct).not.toHaveBeenCalled();
    const bar = await screen.findByRole("status", { name: "Last action" });
    expect(bar).toHaveTextContent("Merged DEV-28's pull request #8 ahead of its order");
    expect(within(bar).queryByRole("button", { name: "Undo" })).toBeNull();
  });

  it("leaves another server's circular wait to that server's page", async () => {
    const { user } = setup({ feed: async () => feedOf([{ ...circular, server: "team" }]) });
    const region = await open(user, /^DEV-28's pull request/);
    expect(within(region).queryByRole("button", { name: "Merge ahead of order" })).toBeNull();
  });

  it("says why an action failed in the Last action bar, and leaves the item", async () => {
    const feedAct = vi.fn(async (): Promise<FeedAction> => ({ id: "a4", server: "", item: merge.id, option: "merge", state: "failed", result: "not approved" }));
    const { user } = setup({ feed: async () => feedOf([merge]), feedAct });
    const region = await open(user, /^Merge DEV-31/);
    await user.click(within(region).getByRole("button", { name: /^Merge/ }));
    await user.click(within(region).getByRole("button", { name: "Confirm Merge" }));
    const bar = await screen.findByRole("status", { name: "Last action" });
    expect(bar).toHaveTextContent("afm could not take it: Merge: Merge DEV-31: pull request #10: not approved");
    expect(within(bar).queryByRole("button", { name: "Undo" })).toBeNull();
    expect(screen.queryByRole("region", { name: /^Details: Merge DEV-31/ })).toBeNull();
  });

  it("says why the server refused an action in the Last action bar", async () => {
    const feedAct = vi.fn(async (): Promise<FeedAction> => Promise.reject(new ApiError(409, "merge DEV-31: checks failed: test")));
    const { user } = setup({ feed: async () => feedOf([merge]), feedAct });
    const region = await open(user, /^Merge DEV-31/);
    await user.click(within(region).getByRole("button", { name: /^Merge/ }));
    await user.click(within(region).getByRole("button", { name: "Confirm Merge" }));
    const bar = await screen.findByRole("status", { name: "Last action" });
    expect(bar).toHaveTextContent("afm could not take it: Merge: Merge DEV-31: pull request #10: merge DEV-31: checks failed: test");
    expect(screen.queryByRole("region", { name: /^Details: Merge DEV-31/ })).toBeNull();
  });

  it("feature 9: shows a plan's tickets at once, longest chain and peak of builders, and opens the full plan in a side panel", async () => {
    const view = {
      ...planOf(9),
      conflict_sets: [{ surface: "invoice-api", tickets: ["DEV-50", "DEV-51"] }],
      held: [{ ticket: "DEV-53", reason: "which tax rule applies?" }],
      parallelism: { tickets: 3, chain: ["DEV-50", "DEV-51"], peak: 2, builders: 4 },
      tickets: [{ key: "DEV-50", title: "API", role: "neither", ready: true, depends_on: [], builds_on: [], produces: [], consumes: [], waits_for_tickets: [], waits_for_contracts: [], builds_on_base: [] }],
    } as unknown as PlanView;
    const runPlan = vi.fn(async () => view);
    const { user } = setup({ feed: async () => feedOf([plan]), runPlan });
    const region = await open(user, /^Approve run 9/);
    expect(await within(region).findByText("3 tickets, up to 2 build at once")).toBeInTheDocument();
    expect(region).toHaveTextContent("Longest chain: 2 tickets (DEV-50, DEV-51)");
    expect(region).toHaveTextContent("Expected peak of builders: 2 of 4");
    expect(region).toHaveTextContent("Plans always wait for your approval.");
    await user.click(within(region).getByRole("button", { name: "Open the full plan" }));
    expect(window.location.hash).toBe("#/needs?plan=9");
    const panel = await screen.findByRole("dialog", { name: "Run 9's plan" });
    expect(await within(panel).findByRole("heading", { level: 1, name: /Plan for run 9/ })).toBeInTheDocument();
    expect(within(panel).getAllByText("DEV-50").length).toBeGreaterThan(0);
    expect(within(panel).getByRole("region", { name: "Held for a person" })).toHaveTextContent("DEV-53: which tax rule applies?");
    expect(within(panel).getByRole("button", { name: "Approve" })).toBeInTheDocument();
    expect(runPlan).toHaveBeenCalledWith(9);
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(window.location.hash).toBe("#/needs");
  });

  it("feature 10: approves and dismisses a plan from its full plan beside Needs you", async () => {
    const view = planOf(9);
    const approvePlan = vi.fn(async () => ({ ...view, state: "approved" }) as PlanView);
    const dismissPlan = vi.fn(async () => ({ ...view, state: "superseded" }) as PlanView);
    const { user } = setup({ feed: async () => feedOf([plan]), runPlan: vi.fn(async () => view), approvePlan, dismissPlan }, "#/needs?plan=9");
    const panel = await screen.findByRole("dialog", { name: "Run 9's plan" });
    await user.click(await within(panel).findByRole("button", { name: "Approve" }));
    await waitFor(() => expect(approvePlan).toHaveBeenCalledWith(9));
    expect(await within(panel).findByText("Approved. afm run starts its run.")).toBeInTheDocument();
    expect(dismissPlan).not.toHaveBeenCalled();
  });

  it("feature 9: opens another server's full plan in place, read on that server", async () => {
    const view = planOf(4);
    const team = fakeClient({ runPlan: vi.fn(async () => view) });
    const { user } = setup({ feed: async () => feedOf([{ ...plan, server: "team", run: 4, title: "Approve run 4's plan" }]), on: vi.fn(() => team) });
    const region = await open(user, /^Approve run 4/);
    await user.click(within(region).getByRole("button", { name: "Open the full plan on team" }));
    expect(window.location.hash).toBe("#/needs?plan=4&server=team");
    const panel = await screen.findByRole("dialog", { name: "Run 4's plan on team" });
    expect(await within(panel).findByRole("heading", { level: 1, name: /Plan for run 4/ })).toBeInTheDocument();
    expect(team.runPlan).toHaveBeenCalledWith(4);
  });

  it("feature 19: lists what is merging on its own and why any waits, leaving ready ones to their Merge items", async () => {
    const merging = [
      { server: "", run: 4, ticket: "DEV-31", pr: 10, waits: "ready", why: "ready" },
      { server: "", run: 4, ticket: "DEV-34", pr: 12, waits: "order", why: "waits its turn to merge (1 ahead)" },
      { server: "", run: 4, ticket: "DEV-35", pr: 13, waits: "ci", why: "CI is running" },
    ];
    setup({ feed: async () => feedOf([merge], { merging }) });
    const section = await screen.findByRole("region", { name: "Merging on their own" });
    const entries = within(within(section).getByRole("list")).getAllByRole("listitem");
    expect(entries.map((e) => e.textContent)).toEqual([
      expect.stringContaining("DEV-34"),
      expect.stringContaining("DEV-35"),
    ]);
    expect(entries[0]).toHaveTextContent("waits its turn to merge (1 ahead)");
    expect(section).toHaveTextContent("afm never merges on its own");
  });

  it("shows server buttons only when more than one server is configured, and filters by them", async () => {
    const feed = async () => feedOf([decision, unknown]);
    const { user } = setup({ feed, server: async () => ({ name: "studio", version: "v1", ui: true, servers: [{ name: "team", ui: "http://t/" }] }) });
    const servers = await screen.findByRole("group", { name: "Servers" });
    await user.click(within(servers).getByRole("button", { name: "team" }));
    expect(within(servers).getByRole("button", { name: "team" })).toHaveAttribute("aria-pressed", "true");
    expect(await screen.findByRole("heading", { level: 1, name: "1 thing needs you" })).toBeInTheDocument();
    expect(await rows()).toHaveLength(1);
  });

  it("shows no server buttons with one server", async () => {
    setup({ feed: async () => feedOf([decision]) });
    await list();
    expect(screen.queryByRole("group", { name: "Servers" })).toBeNull();
  });

  it("says all clear, and that the tab can be closed, with nothing waiting", async () => {
    setup({ feed: async () => feedOf([]) });
    expect(await screen.findByRole("heading", { level: 1, name: "All clear" })).toBeInTheDocument();
    expect(screen.getByText(/Nothing needs you\. You can close this tab/)).toBeInTheDocument();
    expect(screen.getByRole("navigation", { name: "Main" }).querySelector("a")).toHaveAccessibleName("Needs you");
  });

  it("is worked with the keyboard alone: Tab to an item, Enter opens it, Enter takes an option", async () => {
    const feedAct = vi.fn(async (): Promise<FeedAction> => ({ id: "a5", server: "", item: decision.id, option: "1", state: "pending", undo_until: new Date(Date.now() + 10_000).toISOString(), result: "" }));
    const { user } = setup({ feed: async () => feedOf([decision]), feedAct });
    const button = within(await list()).getByRole("button", { name: /^Which schema\?/ });
    act(() => button.focus());
    await user.keyboard("{Enter}");
    expect(button).toHaveAttribute("aria-expanded", "true");
    const region = screen.getByRole("region", { name: /^Details: Which schema\?/ });
    const orders = within(region).getByRole("button", { name: /^orders/ });
    act(() => orders.focus());
    await user.keyboard("{Enter}");
    expect(feedAct).toHaveBeenCalledWith({ server: "", item: decision.id, option: "1" });
  });

  it("asks afm to start ticket keys, an epic key or a document link with its epic, and says which server it picked", async () => {
    const started = vi.mocked(startWork);
    started.mockResolvedValueOnce({ server: "", result: "Planned DEV-1, DEV-2: the plan waits on you here." });
    started.mockResolvedValueOnce({ server: "", epic: "DEV-100", result: "Planning DEV-100's tickets: the plan waits on you here." });
    started.mockResolvedValueOnce({ server: "team", result: "Planned GAD-7: the plan waits on you here." });
    started.mockResolvedValueOnce({ server: "", epic: "DEV-200", result: "Following /src/docs/prd.md as DEV-200" });
    started.mockRejectedValueOnce(new Error("DEV-9 is not a ticket afm can read"));
    const { user } = setup({ feed: async () => feedOf([]) });
    const form = await screen.findByRole("form", { name: "Start work" });
    const box = within(form).getByRole("textbox", { name: /Ticket keys, an epic key or a requirements document link/ });
    const go = async (text: string) => {
      await user.clear(box);
      await user.type(box, text);
      await user.click(within(form).getByRole("button", { name: "Start work" }));
    };
    await go("dev-1, DEV-2");
    expect(started).toHaveBeenLastCalledWith({ tickets: ["DEV-1", "DEV-2"] });
    expect(await within(form).findByRole("status")).toHaveTextContent("Planned DEV-1, DEV-2");
    // One key may be an epic's: afm reads it and plans its tickets.
    await go("DEV-100");
    expect(started).toHaveBeenLastCalledWith({ epic: "DEV-100" });
    expect(await within(form).findByRole("status")).toHaveTextContent("Planning DEV-100's tickets");
    expect(within(form).getByRole("link", { name: "Open DEV-100" })).toHaveAttribute("href", "#/work?epic=DEV-100");
    // afm picked another server: the box says which, and links nothing here.
    await go("GAD-7");
    expect(await within(form).findByRole("status")).toHaveTextContent("Started on team: Planned GAD-7");
    expect(within(form).queryByRole("link")).toBeNull();
    await go("DEV-200 /src/docs/prd.md");
    expect(started).toHaveBeenLastCalledWith({ epic: "DEV-200", path: "/src/docs/prd.md" });
    await go("DEV-9");
    expect(await within(form).findByRole("alert")).toHaveTextContent("DEV-9 is not a ticket afm can read");
    // A link always comes with its epic's key: afm makes no epic.
    await go("https://example.com/prd.md");
    expect(await within(form).findByRole("alert")).toHaveTextContent("A document link needs the key of the epic it is for: add the epic key");
    expect(started).toHaveBeenCalledTimes(5);
  });
});

// The features the old pages carried that now live in Needs you (docs/ui/feature-map.md).
describe("Needs you, the old pages' features", () => {
  const epic = (over: Partial<HomeEpic> = {}): HomeEpic =>
    ({
      epic: "SHOP-1",
      name: "Shop",
      path: "docs/shop.md",
      stage: "drafted",
      followed: true,
      runs: [],
      usage: 0,
      usage_known: false,
      needs_me: { count: 1, items: [{ kind: "approve", text: "2 drafts and changes wait for approval", count: 2 }] },
      ...over,
    }) as HomeEpic;

  it("feature 15: an epic's drafts waiting for approval are a Review drafts item that opens them in place", async () => {
    const shop: Epic = {
      epic: "SHOP-1",
      path: "docs/shop.md",
      name: "Shop",
      stage: "drafted",
      open: 0,
      waiting: 1,
      created: 0,
      built: 0,
      auto_apply: false,
      to_build: [],
      can_build: false,
      questions: [],
      drafts: [
        {
          id: "d1",
          summary: "Cart API",
          kind: "story",
          repo: "acme/shop",
          size: "S",
          criteria: ["a cart keeps its items"],
          depends_on: [],
          clauses: [],
          state: "draft",
          intake: 3,
          version: "1.2",
        },
      ],
      changes: [],
      applied: [],
      repos: ["acme/shop"],
      versions: [],
    };
    const { user } = setup({ feed: async () => feedOf([]), home: async () => ({ epics: [epic()], week: { weekly: 0 } }), epic: vi.fn(async () => shop) });
    const drafts = await screen.findByRole("list", { name: "Drafts to review" });
    const link = within(drafts).getByRole("link", { name: /Review drafts: Shop/ });
    expect(link).toHaveTextContent("2 drafts and changes wait for approval");
    await user.click(link);
    expect(window.location.hash).toBe("#/needs?drafts=SHOP-1");
    const panel = await screen.findByRole("dialog", { name: "Drafts of SHOP-1" });
    expect(await within(panel).findByRole("heading", { name: "Drafts to review · SHOP-1" })).toBeInTheDocument();
    expect(within(panel).getByText("Cart API")).toBeInTheDocument();
  });

  it("feature 17: a document's new version opens its changed clauses and drafts in place", async () => {
    const doc = item({
      id: "document:shop:1",
      kind: "document",
      title: "shop v1.3 was taken in as intake 12, a delta of v1.2: 2 changed, 1 added, 0 removed clauses",
      why: "a followed requirements document changed",
      details: "shop v1.3 was taken in as intake 12, a delta of v1.2",
    });
    const intakeStatus = vi.fn(async () => Promise.reject(new ApiError(404, "intake 12: not here in this test")));
    const { user } = setup({ feed: async () => feedOf([doc]), intakeStatus });
    const region = await open(user, /^shop v1\.3/);
    const link = within(region).getByRole("link", { name: "Review its changes and drafts" });
    expect(link).toHaveAttribute("href", "#/needs?intake=12");
    await user.click(link);
    expect(await screen.findByRole("dialog", { name: "Intake 12" })).toBeInTheDocument();
    await vi.waitFor(() => expect(intakeStatus).toHaveBeenCalledWith(12));
  });

  it("feature 25: an item's ticket opens in the side panel, over Needs you", async () => {
    const { user } = setup({ feed: async () => feedOf([held]) });
    const region = await open(user, /^DEV-4 is held/);
    await user.click(within(region).getByRole("button", { name: "Open DEV-4" }));
    expect(await screen.findByRole("dialog", { name: "Ticket DEV-4" })).toBeInTheDocument();
    expect(window.location.hash).toBe("");
  });

  it("feature 12: + Start work picks a kept project's ready tickets to plan", async () => {
    const { user } = setup({ feed: async () => feedOf([]), projects: async () => [{ name: "widgets", options: {} }] });
    await user.click(await screen.findByRole("button", { name: "Pick tickets from a project" }));
    const form = await screen.findByRole("form", { name: "New run" });
    expect(await within(form).findByLabelText("Project", { exact: true })).toHaveValue("widgets");
    expect(within(form).getByLabelText("Or paste ticket keys", { exact: true })).toBeInTheDocument();
  });

  it("feature 14: + Start work uploads a requirements document", async () => {
    const { user } = setup({ feed: async () => feedOf([]) });
    await user.click(await screen.findByRole("button", { name: "Upload a requirements document" }));
    const form = await screen.findByRole("form", { name: "Start an intake" });
    expect(within(form).getByLabelText(/^Upload a document/)).toBeInTheDocument();
    expect(within(form).getByLabelText(/^Epic/)).toBeInTheDocument();
  });

  it("feature 3: says what afm took care of itself, from the feed", async () => {
    setup({ feed: async () => feedOf([], { resolved: [{ server: "", kind: "routed", ticket: "DEV-71", text: "routed to the repo its plan named" }] }) });
    const section = await screen.findByRole("region", { name: "afm took care of" });
    expect(section).toHaveTextContent("DEV-71routed to the repo its plan named");
  });
});

// Alerts from many workers come as one item per kind, naming the
// machines, each machine's line kept on its own line when opened.
describe("Needs you with many workers", () => {
  const disk = item({
    id: "machine_alert:disk",
    kind: "machine_alert",
    title: "3 workers are low on disk: w1, w2, w3",
    why: "workers low on disk take no new work until they recover",
    since,
    details: [
      "3 workers are low on disk: w1, w2, w3",
      "w1: free disk is 3.9 GiB, under its limit of 18.6 GiB",
      "w2: free disk is 3.9 GiB, under its limit of 18.6 GiB",
      "w3: free disk is 3.9 GiB, under its limit of 18.6 GiB",
    ].join("\n"),
  });
  const offline = item({
    id: "machine_offline:workers",
    kind: "machine_offline",
    title: "2 workers are offline: w1, w2",
    why: "their tickets build elsewhere; each gets work again when it checks in",
    since,
    details: "2 workers are offline: w1, w2\nw1: no check-in for 2 minutes\nw2: no check-in for 3 minutes",
  });

  it("shows one row per kind, its title naming every machine", async () => {
    setup({ feed: async () => feedOf([disk, offline]) });
    const all = await rows();
    expect(all).toHaveLength(2);
    expect(all[0]).toHaveTextContent("3 workers are low on disk: w1, w2, w3");
    expect(all[1]).toHaveTextContent("2 workers are offline: w1, w2");
  });

  it("lists each machine on its own line when the item is opened", async () => {
    const { user } = setup({ feed: async () => feedOf([disk, offline]) });
    const region = await open(user, /^3 workers are low on disk/);
    const text = within(region).getByText(/w1: free disk/, { selector: "pre" });
    for (const m of ["w1", "w2", "w3"]) expect(text.textContent).toMatch(new RegExp(`(^|\\n)${m}: free disk is 3\\.9 GiB`));
    expect(text).toHaveClass("whitespace-pre-wrap");
  });
});
