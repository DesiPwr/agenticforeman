import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import type { Epic, EpicChange, EpicDraft, EpicRow, PersonDecision } from "@/api/types";
import { fakeClient } from "@/test/client";

// The fixtures are shaped as the server's handlers write them: GET /epics
// and GET /epics/{epic} (internal/api/epics.go).
const row: EpicRow = {
  epic: "SHOP-100",
  path: "/src/product/docs/shop.md",
  name: "shop",
  latest: "1.1",
  intake: 7,
  stage: "building",
  open: 0,
  waiting: 0,
  created: 3,
  built: 1,
};

const draft = (id: string, over: Partial<EpicDraft> = {}): EpicDraft => ({
  id,
  summary: `Ticket ${id}`,
  kind: "consumer",
  repo: "shop",
  size: "S",
  criteria: [`Criterion of ${id}`],
  depends_on: [],
  clauses: [],
  state: "draft",
  intake: 6,
  version: "1.0",
  ...over,
});

const edit: EpicChange = {
  id: 4,
  intake: 7,
  kind: "edit",
  ticket: "SHOP-1",
  old_clause: "shop@v1.0#1.s1",
  new_clause: "shop@v1.1#1.s1",
  old_text: "A cart holds items.",
  new_text: "A cart holds items and coupons.",
  state: "proposed",
  version: "1.1",
  action: "edit",
};
const newTicket: EpicChange = { ...edit, id: 5, ticket: "SHOP-2", new_text: "Payment takes wallets.", action: "new ticket" };

const question: PersonDecision = {
  id: 21,
  run_id: 0,
  asker: "intake review",
  question: "Do carts expire?",
  tickets: ["SHOP-100"],
  hold: [],
  options: ["Yes", "No"],
  recommended: 1,
  reason: "The PRD is silent",
  state: "open",
  filed: "2026-12-01T09:05:00Z",
  applied: [],
  intake_id: 6,
  clauses: [],
  owner: "product",
};

function epic(over: Partial<Epic> = {}): Epic {
  return {
    ...row,
    auto_apply: false,
    to_build: [],
    can_build: false,
    questions: [],
    drafts: [],
    changes: [],
    applied: [],
    repos: ["shop"],
    versions: [],
    ...over,
  };
}

// setup opens an epic in Work's side panel and gives the queries of that
// panel, so the Work screen around it is not searched.
function setup(over: Parameters<typeof fakeClient>[0] = {}, key = "SHOP-100") {
  const client = fakeClient(over);
  window.location.hash = `#/work?epic=${key}`;
  render(<App client={client} events={() => () => {}} />);
  return within(screen.getByRole("dialog", { name: `Epic ${key}` }));
}

afterEach(() => vi.restoreAllMocks());

describe("an epic's panel", () => {
  it("leads with the pull requests waiting on approval, each with what it unblocks, in merge-line order", async () => {
    const needs = {
      count: 2,
      items: [],
      approvals: [
        { run: 3, ticket: "SHOP-1", pr: 8, url: "https://github.com/o/shop/pull/8", unblocks: 2 },
        { run: 3, ticket: "SHOP-2", pr: 9, url: "https://github.com/o/shop/pull/9", unblocks: 0 },
      ],
    };
    const p = setup({ epic: async () => epic({ needs_me: needs }) });
    const list = await p.findByRole("list", { name: "Waiting on approval" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows.map((li) => li.textContent)).toEqual([
      "Approve SHOP-1 #8: unblocks 2 tickets",
      "Approve SHOP-2 #9: unblocks no other ticket",
    ]);
    expect(within(list).getAllByRole("link")[0]).toHaveAttribute("href", "https://github.com/o/shop/pull/8");
    // It comes before everything else the page shows.
    const stages = p.getByRole("list", { name: "Stages" });
    expect(list.compareDocumentPosition(stages) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("shows its stage line with live progress", async () => {
    const p = setup({ epic: async () => epic({ stage: "reviewing", started_at: "2026-12-02T09:00:00Z" }) });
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
    expect(within(stages).getByText("reviewing")).toHaveAttribute("aria-current", "step");
    expect(p.getByRole("status", { name: "Stage" })).toHaveTextContent("Reviewing");
  });

  it("reads the tickets' statuses afresh on Refresh, and polls while they are being read", async () => {
    const user = userEvent.setup();
    const read = vi
      .fn()
      .mockResolvedValueOnce(epic({ built: 0, counts_refreshing: true }))
      .mockResolvedValue(epic({ built: 1, counts_at: "2026-12-03T09:00:00Z" }));
    const refreshEpic = vi.fn(async () => epic({ built: 2, counts_at: "2026-12-03T09:05:00Z" }));
    const p = setup({ epic: read, refreshEpic });
    expect(await p.findByRole("status", { name: "Stage" })).toHaveTextContent("reading the tracker");
    await vi.waitFor(() => expect(p.getByRole("status", { name: "Stage" })).toHaveTextContent("3 tickets created, 1 built."), { timeout: 3000 });
    await user.click(p.getByRole("button", { name: "Refresh" }));
    expect(refreshEpic).toHaveBeenCalledWith("SHOP-100");
    expect(await p.findByText(/3 tickets created, 2 built\./)).toBeInTheDocument();
  });

  it("names the questions it waits on, each with its options", async () => {
    const p = setup({ epic: async () => epic({ stage: "waiting", open: 1, questions: [question] }) });
    const stages = await p.findByRole("list", { name: "Stages" });
    expect(within(stages).getByText("waiting on 1 question")).toHaveAttribute("aria-current", "step");
    const qs = p.getByRole("list", { name: "Questions" });
    expect(within(qs).getByText("Do carts expire?")).toBeInTheDocument();
  });

  it("lists drafts across versions with Edit, Drop and Approve, and changes with what approving them does", async () => {
    const user = userEvent.setup();
    const approveDraft = vi.fn(async () => draft("T1", { state: "approved" }));
    const dropDraft = vi.fn(async () => draft("T2", { state: "dropped" }));
    const approveEpicChange = vi.fn(async () => ({ epic: "SHOP-100", approved: 1, created: [], problems: [] }));
    const e = epic({ stage: "drafts ready", waiting: 4, drafts: [draft("T1"), draft("T2"), draft("F3", { intake: 7, version: "1.1" })], changes: [edit, newTicket] });
    const read = vi.fn(async () => e);
    const p = setup({ epic: read, approveDraft, dropDraft, approveEpicChange });
    const list = await p.findByRole("list", { name: "Drafts" });
    expect(within(list).getByText("Ticket F3").closest("li")).toHaveTextContent("v1.1");
    for (const name of ["Edit Ticket T1", "Drop Ticket T1", "Approve Ticket T1"]) expect(within(list).getByRole("button", { name })).toBeInTheDocument();
    expect(within(list).getByText(/Edit SHOP-1/).closest("li")).toHaveTextContent("A cart holds items and coupons.");
    expect(within(list).getByText(/New ticket for SHOP-2/)).toBeInTheDocument();

    await user.click(within(list).getByRole("button", { name: "Approve Ticket T1" }));
    expect(approveDraft).toHaveBeenCalledWith(6, "T1");
    await user.click(within(list).getByRole("button", { name: "Drop Ticket T2" }));
    expect(dropDraft).toHaveBeenCalledWith(6, "T2");
    await user.click(within(list).getByRole("button", { name: "Approve change 4" }));
    expect(approveEpicChange).toHaveBeenCalledWith("SHOP-100", 4);
    await vi.waitFor(() => expect(read.mock.calls.length).toBeGreaterThanOrEqual(4));
  });

  it("shows a draft's description and why it depends on each ticket, and edits the description", async () => {
    const user = userEvent.setup();
    const t2 = draft("T2", {
      description: "## Story\n\nAs a shopper, I want coupons.",
      depends_on: ["T1", "SHOP-9"],
      depends_on_reasons: { T1: "the coupons table" },
    });
    const editDraft = vi.fn(async () => ({ ...t2, description: "As a clerk." }));
    const p = setup({ epic: vi.fn(async () => epic({ stage: "drafts ready", waiting: 1, drafts: [t2] })), editDraft });
    const list = await p.findByRole("list", { name: "Drafts" });
    const item = within(list).getByText("Ticket T2").closest("li") as HTMLElement;
    expect(within(item).getByLabelText("Description")).toHaveTextContent("As a shopper, I want coupons.");
    const deps = within(item).getByRole("list", { name: "Depends on" });
    expect(within(deps).getAllByRole("listitem").map((li) => li.textContent)).toEqual(["T1: the coupons table", "SHOP-9"]);

    await user.click(within(list).getByRole("button", { name: "Edit Ticket T2" }));
    const desc = within(list).getByLabelText("Description");
    expect(desc).toHaveValue("## Story\n\nAs a shopper, I want coupons.");
    await user.clear(desc);
    await user.type(desc, "As a clerk.");
    await user.click(within(list).getByRole("button", { name: "Save" }));
    expect(editDraft).toHaveBeenCalledWith(6, "T2", { title: "Ticket T2", criteria: ["Criterion of T2"], description: "As a clerk." });
  });

  it("approves a change for a new clause through the epic, and shows what did not go through", async () => {
    const user = userEvent.setup();
    const added: EpicChange = { ...edit, id: 6, kind: "ticket", ticket: undefined, old_clause: undefined, old_text: undefined, action: "new ticket" };
    const approveEpicChange = vi.fn(async () => ({ epic: "SHOP-100", approved: 0, created: [], problems: ["SHOP-1: the tracker is down"] }));
    const p = setup({ epic: async () => epic({ stage: "drafts ready", waiting: 1, changes: [added] }), approveEpicChange });
    const list = await p.findByRole("list", { name: "Drafts" });
    expect(within(list).getByText(/New ticket for shop@v1.1#1.s1/)).toBeInTheDocument();
    await user.click(within(list).getByRole("button", { name: "Approve change 6" }));
    expect(approveEpicChange).toHaveBeenCalledWith("SHOP-100", 6);
    expect(await p.findByRole("alert")).toHaveTextContent("SHOP-1: the tracker is down");
  });

  it("dismisses one change with a reason, writing nothing to the tracker", async () => {
    const user = userEvent.setup();
    const dismissEpicChange = vi.fn(async () => ({ epic: "SHOP-100", dismissed: [4] }));
    const read = vi.fn(async () => epic({ stage: "drafts ready", waiting: 2, changes: [edit, newTicket] }));
    const p = setup({ epic: read, dismissEpicChange });
    const list = await p.findByRole("list", { name: "Drafts" });
    await user.click(within(list).getByRole("button", { name: "Dismiss change 4" }));
    const confirm = within(list).getByRole("button", { name: "Dismiss" });
    expect(confirm).toBeDisabled();
    await user.type(within(list).getByRole("textbox", { name: "Why dismiss change 4?" }), "duplicate of SHOP-9");
    await user.click(confirm);
    expect(dismissEpicChange).toHaveBeenCalledWith("SHOP-100", 4, "duplicate of SHOP-9");
    await vi.waitFor(() => expect(read.mock.calls.length).toBeGreaterThanOrEqual(2));
  });

  it("dismisses every change with one reason", async () => {
    const user = userEvent.setup();
    const dismissEpicChanges = vi.fn(async () => ({ epic: "SHOP-100", dismissed: [4, 5] }));
    const p = setup({ epic: async () => epic({ stage: "drafts ready", waiting: 2, changes: [edit, newTicket] }), dismissEpicChanges });
    await user.click(await p.findByRole("button", { name: "Dismiss all changes" }));
    await user.type(p.getByRole("textbox", { name: "Why dismiss all 2 changes?" }), "v1.1 is withdrawn");
    await user.click(p.getByRole("button", { name: "Dismiss 2" }));
    expect(dismissEpicChanges).toHaveBeenCalledWith("SHOP-100", "v1.1 is withdrawn");
  });

  it("shows no approve all once every draft is created and no change waits", async () => {
    const p = setup({ epic: async () => epic({ stage: "ready to build", waiting: 0, drafts: [draft("T1", { state: "created", ticket: "SHOP-1" })] }) });
    expect(await p.findByRole("list", { name: "Drafts" })).toHaveTextContent("Ticket T1");
    expect(p.queryByRole("button", { name: "Approve all" })).not.toBeInTheDocument();
    expect(p.queryByRole("button", { name: "Dismiss all changes" })).not.toBeInTheDocument();
  });

  it("says which changes approve all skipped", async () => {
    const user = userEvent.setup();
    const skipped = ["Skipped change 5: shop@v1.1#3.s1 is carried by SHOP-9 already, so no ticket was created; it is closed as superseded."];
    const approveEpic = vi.fn(async () => ({ epic: "SHOP-100", approved: 0, created: [], problems: [], skipped }));
    const p = setup({ epic: async () => epic({ stage: "drafts ready", waiting: 1, changes: [newTicket] }), approveEpic });
    await user.click(await p.findByRole("button", { name: "Approve all" }));
    await user.click(within(p.getByRole("alertdialog")).getByRole("button", { name: "Approve 1" }));
    expect(await p.findByRole("status", { name: "Approve all" })).toHaveTextContent("carried by SHOP-9 already");
  });

  it("approves all after a confirm naming the count and the epic", async () => {
    const user = userEvent.setup();
    const approveEpic = vi.fn(async () => ({ epic: "SHOP-100", approved: 4, created: ["SHOP-3", "SHOP-4"], problems: [] }));
    const p = setup({ epic: async () => epic({ stage: "drafts ready", waiting: 4, drafts: [draft("T1"), draft("T2")], changes: [edit, newTicket] }), approveEpic });
    await user.click(await p.findByRole("button", { name: "Approve all" }));
    const confirm = p.getByRole("alertdialog");
    expect(confirm).toHaveTextContent("Approve 4 drafts and changes in SHOP-100?");
    expect(approveEpic).not.toHaveBeenCalled();
    await user.click(within(confirm).getByRole("button", { name: "Approve 4" }));
    expect(approveEpic).toHaveBeenCalledWith("SHOP-100");
    expect(await p.findByRole("status", { name: "Approve all" })).toHaveTextContent("Created SHOP-3, SHOP-4.");
  });

  it("offers approve all for drafts approved one by one but not created yet", async () => {
    const user = userEvent.setup();
    const approveEpic = vi.fn(async () => ({ epic: "SHOP-100", approved: 1, created: ["SHOP-1"], problems: [] }));
    const p = setup({ epic: async () => epic({ stage: "drafts ready", waiting: 1, created: 0, drafts: [draft("T1", { state: "approved" })] }), approveEpic });
    expect(await p.findByRole("status", { name: "Stage" })).toHaveTextContent("1 draft or change waits for approval or creation");
    await user.click(p.getByRole("button", { name: "Approve all" }));
    await user.click(within(p.getByRole("alertdialog")).getByRole("button", { name: "Approve 1" }));
    expect(approveEpic).toHaveBeenCalledWith("SHOP-100");
  });

  it("turns on applying PRD changes without asking, and lists what it applied", async () => {
    const user = userEvent.setup();
    const applied = ["Rewrote SHOP-1's criteria for shop@v1.1#1.s1 (shop v1.1)."];
    const setEpicSettings = vi.fn(async () => epic({ auto_apply: true, applied }));
    const p = setup({ epic: async () => epic({ applied }), setEpicSettings });
    const box = await p.findByRole("checkbox", { name: "Apply PRD changes without asking" });
    expect(box).not.toBeChecked();
    await user.click(box);
    expect(setEpicSettings).toHaveBeenCalledWith("SHOP-100", { auto_apply: true });
    await vi.waitFor(() => expect(box).toBeChecked());
    expect(p.getByRole("list", { name: "Applied" })).toHaveTextContent("Rewrote SHOP-1's criteria");
  });

  it("shows an epic's existing tickets with where their criteria came from, and the clauses none carries", async () => {
    const tickets = [
      draft("SHOP-1", { summary: "Cart", state: "created", ticket: "SHOP-1", criteria_source: "found" }),
      draft("SHOP-2", { summary: "Pay", state: "created", ticket: "SHOP-2", criteria_source: "recovered" }),
      draft("SHOP-3", { summary: "Misc", state: "created", ticket: "SHOP-3", criteria: [], criteria_source: "missing" }),
    ];
    const p = setup(
      { epic: async () => epic({ stage: "ready to build", existing: true, drafts: tickets, to_build: ["SHOP-1", "SHOP-2", "SHOP-3"], uncarried: ["shop@v1.0#2.s1"] }) },
    );
    const list = await p.findByRole("list", { name: "Tickets" });
    const items = within(list).getAllByRole("listitem").filter((li) => li.querySelector("h3"));
    expect(items[0]).toHaveTextContent("criteria found");
    expect(items[1]).toHaveTextContent("criteria recovered: confirm them");
    expect(items[2]).toHaveTextContent("no criteria: held until they are written");
    expect(p.getByText(/were written before afm/)).toBeInTheDocument();
    expect(p.getByRole("list", { name: "Uncarried clauses" })).toHaveTextContent("shop@v1.0#2.s1");
    expect(p.queryByRole("button", { name: "Approve all" })).not.toBeInTheDocument();
  });

  it("says when following stopped and why, and restarts it", async () => {
    const user = userEvent.setup();
    const restartEpic = vi.fn(async () => epic());
    const p = setup(
      { epic: async () => epic({ stage: "built", built: 3, stopped_at: "2026-12-02T09:00:00Z", stop_reason: "every ticket of SHOP-100 is done (3 of 3)" }), restartEpic },
    );
    expect(await p.findByRole("status", { name: "PRD" })).toHaveTextContent("every ticket of SHOP-100 is done (3 of 3)");
    await user.click(p.getByRole("button", { name: "Follow the PRD again" }));
    expect(restartEpic).toHaveBeenCalledWith("SHOP-100");
  });

  it("links each version to its history view", async () => {
    const p = setup(
      {
        epic: async () =>
          epic({ versions: [{ id: 6, name: "shop", epic: "SHOP-100", format: "markdown", version: "1.0", clauses: 2, by: "ann", created: "2026-12-01T09:00:00Z" }] }),
      },
    );
    expect(await p.findByRole("link", { name: "v1.0" })).toHaveAttribute("href", "#/needs?intake=6");
  });

  it("marks a version never drafted that a newer one superseded", async () => {
    const v = { name: "shop", epic: "SHOP-100", format: "markdown", clauses: 2, by: "ann", created: "2026-12-01T09:00:00Z" };
    const p = setup({ epic: async () => epic({ versions: [{ ...v, id: 1, version: "1.9", stage: "superseded" }, { ...v, id: 2, version: "1.10" }] }) });
    const history = await p.findByRole("region", { name: "History" });
    expect(within(history).getAllByRole("listitem").map((li) => li.textContent)).toEqual(["v1.9 superseded", "v1.10"]);
  });

  it("says an answered version waits for drafting to start, never that it is drafting", async () => {
    const p = setup({ epic: async () => epic({ stage: "waiting", open: 0 }) });
    expect(await p.findByRole("status", { name: "Stage" })).toHaveTextContent("Every question is answered; drafting has not started.");
  });

  it("says an unknown epic is not there", async () => {
    const p = setup({}, "NOPE-1");
    expect(await p.findByRole("alert")).toHaveTextContent("NOPE-1 could not be read");
  });
});
