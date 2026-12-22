import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import { ApiError } from "@/api/client";
import type { Clause, Draft, IntakeDelta, IntakeDoc, IntakeDraftResult, IntakeLedger, IntakeStatus, LedgerRow, PersonDecision, Project } from "@/api/types";
import { fakeClient } from "@/test/client";

// The fixtures are shaped as the server's handlers write them: GET /intake,
// GET /intake/{id}/status, /ledger and /drafts (internal/api/intake.go and
// intakeledger.go).
const doc: IntakeDoc = { id: 3, name: "prd-billing", epic: "DEV-10", format: "markdown", version: "1.3", clauses: 3, by: "naresh", created: "2026-12-01T09:00:00Z" };

const totals: Clause = { id: "prd-billing@v1.3#4.2.1.s1", requirement: "4.2.1", sentence: 1, text: "The account page shows invoice totals." };
const scope: Clause = { id: "prd-billing@v1.3#4.2.1.s2", requirement: "4.2.1", sentence: 2, label: "Scope", text: "Only paid invoices count." };
const exports: Clause = { id: "prd-billing@v1.3#4.3.s1", requirement: "4.3", sentence: 1, text: "Exports are out of scope." };

const question: PersonDecision = {
  id: 21,
  run_id: 0,
  asker: "intake review",
  question: "Do refunds count against the totals?",
  tickets: ["DEV-10"],
  hold: [],
  options: ["Yes, net of refunds", "No, gross totals"],
  recommended: 1,
  reason: "The PRD is silent",
  state: "open",
  filed: "2026-12-01T09:05:00Z",
  applied: [],
  intake_id: 3,
  clauses: [totals.id],
  owner: "product",
};

const draft: Draft = {
  id: "d1",
  summary: "Show invoice totals on the account page",
  kind: "feature",
  repo: "web",
  size: "S",
  criteria: ["Totals show on the account page", "Only paid invoices count"],
  depends_on: [],
  clauses: [totals.id, scope.id],
  state: "draft",
};
const created: Draft = { ...draft, state: "created", ticket: "DEV-40", url: "https://linear.app/x/DEV-40" };

function status(stage: IntakeStatus["stage"], over: Partial<IntakeStatus> = {}): IntakeStatus {
  const questions = stage === "waiting" ? [question, { ...question, id: 22, question: "Which currency?" }] : [];
  return { id: 3, name: "prd-billing", version: "1.3", epic: "DEV-10", stage, open: questions.length, questions, ...over };
}

const undrafted: IntakeLedger = {
  id: 3,
  rows: [totals, scope, exports].map((clause): LedgerRow => ({ clause, status: "uncarried" })),
  uncarried: [totals.id, scope.id, exports.id],
  flagged: [],
};

function ledger(ticket?: string): IntakeLedger {
  return {
    id: 3,
    rows: [
      { clause: totals, status: "carried", drafts: ["d1"], ...(ticket ? { tickets: [ticket] } : {}) },
      { clause: scope, status: "carried", drafts: ["d1"] },
      { clause: exports, status: "deferred", reason: "phase 2" },
    ],
    uncarried: [],
    flagged: [],
  };
}

const project: Project = { name: "billing", options: {} };

// Uploading a document is Needs you's + Start work.
function setup(over: Parameters<typeof fakeClient>[0] = {}, hash = "#/needs") {
  const client = fakeClient(over);
  window.location.hash = hash;
  render(<App client={client} events={() => () => {}} />);
  return client;
}

// open shows an intake in Needs you's side panel and gives the queries of
// that panel, so the screen around it is not searched.
function open(over: Parameters<typeof fakeClient>[0] = {}, id = 3) {
  setup(over, `#/needs?intake=${id}`);
  return within(screen.getByRole("dialog", { name: `Intake ${id}` }));
}

// uploadForm opens + Start work's Upload a requirements document and gives
// its Start an intake form.
async function uploadForm(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole("button", { name: "Upload a requirements document" }));
  return screen.findByRole("form", { name: "Start an intake" });
}

// stage is one intake at a stage, read through the three calls the page
// makes.
function stage(st: IntakeStatus, l: IntakeLedger, drafts: Draft[]) {
  return { intakeStatus: vi.fn(async () => st), intakeLedger: vi.fn(async () => l), intakeDrafts: vi.fn(async () => drafts) };
}

afterEach(() => vi.restoreAllMocks());

describe("uploading a requirements document from Needs you", () => {
  it("starts an intake from a Markdown upload, with the epic and version, and opens it", async () => {
    const user = userEvent.setup();
    const startIntake = vi.fn(async () => ({ ...doc, id: 9 }));
    setup({ intakes: async () => [], startIntake });
    const form = await uploadForm(user);
    await user.type(within(form).getByLabelText("Epic"), "DEV-10");
    await user.type(within(form).getByLabelText("Version"), "1.3");
    const file = new File(["# 4.2.1 Totals\n"], "PRD Billing.md", { type: "text/markdown" });
    await user.upload(within(form).getByLabelText("Upload a document"), file);
    await user.click(within(form).getByRole("button", { name: "Start intake" }));
    expect(startIntake).toHaveBeenCalledWith({ name: "prd-billing", epic: "DEV-10", format: "markdown", text: "# 4.2.1 Totals\n", version: "1.3" });
    await vi.waitFor(() => expect(window.location.hash).toBe("#/needs?intake=9"));
  });

  it("picks only Markdown, the one format the server reads", async () => {
    const user = userEvent.setup();
    setup({ intakes: async () => [] });
    const form = await uploadForm(user);
    expect(within(form).getByLabelText("Upload a document")).toHaveAttribute("accept", ".md,.markdown");
    expect(within(form).queryByLabelText("Document path")).not.toBeInTheDocument();
  });

  it("refuses a document that is not Markdown before it sends anything", async () => {
    const user = userEvent.setup({ applyAccept: false });
    const startIntake = vi.fn(async () => doc);
    setup({ intakes: async () => [], startIntake });
    const form = await uploadForm(user);
    await user.type(within(form).getByLabelText("Epic"), "DEV-10");
    await user.upload(within(form).getByLabelText("Upload a document"), new File(["%PDF"], "prd.pdf", { type: "application/pdf" }));
    await user.click(within(form).getByRole("button", { name: "Start intake" }));
    expect(within(form).getByRole("alert")).toHaveTextContent("Only Markdown");
    expect(startIntake).not.toHaveBeenCalled();
  });

  it("asks for an epic and a document before it sends anything", async () => {
    const user = userEvent.setup();
    const startIntake = vi.fn(async () => doc);
    setup({ intakes: async () => [], startIntake });
    const form = await uploadForm(user);
    await user.click(within(form).getByRole("button", { name: "Start intake" }));
    expect(within(form).getByRole("alert")).toHaveTextContent("Give the epic and a Markdown document");
    expect(startIntake).not.toHaveBeenCalled();
  });

  it("shows the server's refusal", async () => {
    const user = userEvent.setup();
    setup({ intakes: async () => [], startIntake: async () => Promise.reject(new ApiError(409, "prd-billing v1.3 is already intake 3")) });
    const form = await uploadForm(user);
    await user.type(within(form).getByLabelText("Epic"), "DEV-10");
    await user.upload(within(form).getByLabelText("Upload a document"), new File(["# 1"], "prd-billing.md"));
    await user.click(within(form).getByRole("button", { name: "Start intake" }));
    expect(await within(form).findByRole("alert")).toHaveTextContent("prd-billing v1.3 is already intake 3");
  });

  it("names the document from its file, and the name can be changed", async () => {
    const user = userEvent.setup();
    const startIntake = vi.fn(async () => ({ ...doc, id: 9 }));
    setup({ intakes: async () => [], startIntake });
    const form = await uploadForm(user);
    await user.type(within(form).getByLabelText("Epic"), "DEV-10");
    await user.upload(within(form).getByLabelText("Upload a document"), new File(["# 1"], "ORBIT Lookup.md"));
    const name = within(form).getByLabelText("Name");
    expect(name).toHaveValue("orbit-lookup");
    await user.clear(name);
    await user.type(name, "orbit");
    await user.click(within(form).getByRole("button", { name: "Start intake" }));
    expect(startIntake).toHaveBeenCalledWith({ name: "orbit", epic: "DEV-10", format: "markdown", text: "# 1" });
  });

  it("starts a new version of a document held for the epic as a delta of its latest version", async () => {
    const user = userEvent.setup();
    const startIntake = vi.fn(async () => ({ ...doc, id: 9, version: "1.10", delta_from: "1.9" }));
    const held = [
      { ...doc, id: 5, name: "orbit-lookup", version: "1.9", delta_from: "1.8" },
      { ...doc, id: 4, name: "orbit-lookup", version: "1.8" },
      { ...doc, id: 2, name: "prd-other", epic: "DEV-20" },
    ];
    setup({ intakes: async () => held, startIntake });
    const form = await uploadForm(user);
    await user.type(within(form).getByLabelText("Epic"), "DEV-10");
    const of = within(form).getByLabelText("A new version of");
    expect(within(of).getAllByRole("option").map((o) => o.textContent)).toEqual(["Nothing held: a new document", "orbit-lookup (latest v1.9)"]);
    await user.selectOptions(of, "orbit-lookup");
    expect(within(form).getByLabelText("Name")).toHaveValue("orbit-lookup");
    await user.upload(within(form).getByLabelText("Upload a document"), new File(["Version: 1.10\n"], "requirements.md"));
    expect(within(form).getByLabelText("Name")).toHaveValue("orbit-lookup");
    await user.click(within(form).getByRole("button", { name: "Start intake" }));
    expect(startIntake).toHaveBeenCalledWith({ name: "orbit-lookup", epic: "DEV-10", format: "markdown", text: "Version: 1.10\n", delta_from: "1.9" });
    await vi.waitFor(() => expect(window.location.hash).toBe("#/needs?intake=9"));
  });

  it("shows the server's refusal to compare with a version that is not the latest", async () => {
    const user = userEvent.setup();
    const refusal = "take in prd-billing v1.5: v1.4 is kept, so compare with it, not v1.3: not the latest version";
    setup({ intakes: async () => [doc], startIntake: async () => Promise.reject(new ApiError(409, refusal)) });
    const form = await uploadForm(user);
    await user.type(within(form).getByLabelText("Epic"), "DEV-10");
    await user.selectOptions(within(form).getByLabelText("A new version of"), "prd-billing");
    await user.upload(within(form).getByLabelText("Upload a document"), new File(["# 1"], "prd-billing.md"));
    await user.click(within(form).getByRole("button", { name: "Start intake" }));
    expect(await within(form).findByRole("alert")).toHaveTextContent("v1.4 is kept, so compare with it");
  });
});

describe("a new version of an intake's document", () => {
  const latest: IntakeDoc = { ...doc, id: 5, version: "1.4", delta_from: "1.3" };
  const delta: IntakeDelta = {
    from: "1.3",
    unchanged: 2,
    changed: [{ old: totals, new: { ...totals, id: "prd-billing@v1.4#4.2.1.s1", text: "The account page shows invoice totals, less discounts." } }],
    added: [{ id: "prd-billing@v1.4#6.s1", requirement: "6", sentence: 1, text: "Invoices are emailed." }],
    removed: [exports],
    proposals: [
      { id: 1, intake: 5, kind: "edit", ticket: "DEV-40", old_clause: totals.id, new_clause: "prd-billing@v1.4#4.2.1.s1", state: "proposed" },
      { id: 2, intake: 5, kind: "ticket", new_clause: "prd-billing@v1.4#6.s1", new_text: "Invoices are emailed.", state: "proposed" },
    ],
    report: [{ old: exports, tickets: ["DEV-41"], recommendation: "no work", why: "no ticket carries it" }],
  };

  it("is offered on the latest version's panel, and starts the delta from it", async () => {
    const user = userEvent.setup();
    const startIntake = vi.fn(async () => ({ ...latest, id: 9, version: "1.5" }));
    const p = open({ ...stage(status("drafted", { id: 5, version: "1.4" }), ledger(), [draft]), intakes: async () => [latest, doc], intakeDelta: async () => delta, startIntake }, 5);
    await user.click(await p.findByRole("button", { name: "Upload a new version" }));
    const form = p.getByRole("form", { name: "Start an intake" });
    expect(within(form).getByLabelText("Epic")).toHaveValue("DEV-10");
    expect(within(form).getByLabelText("A new version of")).toHaveValue("prd-billing");
    await user.upload(within(form).getByLabelText("Upload a document"), new File(["Version: 1.5\n"], "requirements.md"));
    await user.click(within(form).getByRole("button", { name: "Start intake" }));
    expect(startIntake).toHaveBeenCalledWith({ name: "prd-billing", epic: "DEV-10", format: "markdown", text: "Version: 1.5\n", delta_from: "1.4" });
    await vi.waitFor(() => expect(window.location.hash).toBe("#/needs?intake=9"));
  });

  it("is not offered on an older version's panel", async () => {
    const p = open({ ...stage(status("drafted"), ledger(), [draft]), intakes: async () => [latest, doc] });
    expect(await p.findByRole("heading", { level: 1, name: "prd-billing v1.3" })).toBeInTheDocument();
    await p.findByRole("table", { name: "Ledger" });
    expect(p.queryByRole("button", { name: "Upload a new version" })).not.toBeInTheDocument();
  });

  it("shows what a delta found on the new version's panel", async () => {
    const intakeDelta = vi.fn(async () => delta);
    const p = open({ ...stage(status("drafted", { id: 5, version: "1.4" }), ledger(), [draft]), intakes: async () => [latest, doc], intakeDelta }, 5);
    const changes = await p.findByRole("region", { name: "Changes from v1.3" });
    expect(intakeDelta).toHaveBeenCalledWith(5);
    expect(changes).toHaveTextContent("2 clauses unchanged keep their ledger entries");
    expect(changes).toHaveTextContent("Changed");
    expect(changes).toHaveTextContent("Was: The account page shows invoice totals.");
    expect(changes).toHaveTextContent("Now: The account page shows invoice totals, less discounts.");
    expect(changes).toHaveTextContent("Added");
    expect(changes).toHaveTextContent("Invoices are emailed.");
    expect(changes).toHaveTextContent("Removed");
    expect(changes).toHaveTextContent("Exports are out of scope.");
    expect(within(changes).getByRole("list", { name: "Recommended" })).toHaveTextContent("DEV-41: no work, no ticket carries it");
    const proposed = within(changes).getByRole("list", { name: "Proposed changes" });
    expect(within(proposed).getAllByRole("listitem")[0]).toHaveTextContent("Edit DEV-40");
    expect(within(proposed).getAllByRole("listitem")[1]).toHaveTextContent("New ticket for 6.s1");
  });

  it("reads no delta for a document taken in whole", async () => {
    const intakeDelta = vi.fn(async () => delta);
    const p = open({ ...stage(status("drafted"), ledger(), [draft]), intakes: async () => [doc], intakeDelta });
    await p.findByRole("table", { name: "Ledger" });
    expect(intakeDelta).not.toHaveBeenCalled();
    expect(p.queryByRole("region", { name: /^Changes from/ })).not.toBeInTheDocument();
  });
});

describe("one intake's stages", () => {
  it.each([
    ["indexed", "Not reviewed yet"],
    ["waiting", "Waiting on 2 questions"],
    ["ready", "Every question is answered"],
    ["uncarried", "3 clauses are not carried yet"],
    ["drafted", "Every clause is carried"],
  ] as const)("%s", async (st, says) => {
    const errors = vi.spyOn(console, "error");
    const drafted = st === "uncarried" || st === "drafted";
    const calls = stage(status(st, st === "uncarried" ? { uncarried: undrafted.uncarried } : {}), drafted ? ledger() : undrafted, drafted ? [draft] : []);
    const p = open(calls);
    expect(await p.findByRole("heading", { level: 1, name: "prd-billing v1.3" })).toBeInTheDocument();
    expect(calls.intakeStatus).toHaveBeenCalledWith(3);
    expect(calls.intakeLedger).toHaveBeenCalledWith(3);
    expect(calls.intakeDrafts).toHaveBeenCalledWith(3);
    expect(p.getByRole("status", { name: "Stage" })).toHaveTextContent(says);
    expect(p.queryByRole("button", { name: "Review and draft" }) !== null).toBe(st === "indexed" || st === "ready");
    expect(p.queryByRole("button", { name: `Approve ${draft.summary}` }) !== null).toBe(drafted);
    expect(p.queryByRole("button", { name: "Approve all" }) !== null).toBe(drafted);
    expect(p.queryByRole("button", { name: /^Plan \d+ tickets$/ })).not.toBeInTheDocument();
    expect(errors).not.toHaveBeenCalled();
  });

  it("reviews and drafts a not reviewed intake for a repo, then reads it again", async () => {
    const user = userEvent.setup();
    const calls = stage(status("indexed"), undrafted, []);
    const draftIntake = vi.fn(async () => ({ id: 3, waiting: true, uncarried: [] }));
    const p = open({ ...calls, draftIntake });
    await user.click(await p.findByRole("button", { name: "Review and draft" }));
    expect(await p.findByRole("alert")).toHaveTextContent("Give the repo");
    expect(draftIntake).not.toHaveBeenCalled();
    await user.type(p.getByLabelText("Repo"), "web");
    calls.intakeStatus.mockResolvedValue(status("waiting"));
    await user.click(p.getByRole("button", { name: "Review and draft" }));
    expect(draftIntake).toHaveBeenCalledWith(3, { repo: "web" });
    expect(await p.findByRole("status", { name: "Stage" })).toHaveTextContent("Waiting on 2 questions");
  });

  it("reviews and drafts in the recorded repo with one click, and can change it", async () => {
    const user = userEvent.setup();
    const calls = stage(status("ready", { repo: "/src/billing" }), undrafted, []);
    const draftIntake = vi.fn(async (): Promise<IntakeDraftResult> => ({ id: 3, waiting: false, uncarried: [], started: "drafting" }));
    const p = open({ ...calls, draftIntake });
    const form = await p.findByRole("form", { name: "Review and draft" });
    expect(form).toHaveTextContent("/src/billing");
    expect(p.queryByLabelText("Repo")).not.toBeInTheDocument();
    await user.click(p.getByRole("button", { name: "Review and draft" }));
    expect(draftIntake).toHaveBeenCalledWith(3, {});

    await user.click(p.getByRole("button", { name: "Change repo" }));
    const field = p.getByLabelText("Repo");
    expect(field).toHaveValue("/src/billing");
    await user.clear(field);
    await user.type(field, "/src/other");
    await user.click(p.getByRole("button", { name: "Review and draft" }));
    expect(draftIntake).toHaveBeenLastCalledWith(3, { repo: "/src/other" });
  });

  it("offers the stack recipes' repos when the intake has none, and says the field takes a folder", async () => {
    const user = userEvent.setup();
    const repos = [{ recipe: "api", github: "acme/api" }, { recipe: "web", github: "acme/web", dir: "/src/web" }];
    const draftIntake = vi.fn(async (): Promise<IntakeDraftResult> => ({ id: 3, waiting: false, uncarried: [], started: "reviewing" }));
    const p = open({ ...stage(status("indexed", { repos }), undrafted, []), draftIntake });
    const field = await p.findByLabelText("Repo");
    expect(field).toHaveValue("");
    expect(field).toHaveAccessibleDescription(/folder on this machine/);
    expect(p.queryByText(/as the pack names it/)).not.toBeInTheDocument();
    const pick = p.getByRole("combobox", { name: "Stack recipe's repo" });
    expect(within(pick).getByRole("option", { name: /acme\/api/ })).toBeDisabled();
    await user.selectOptions(pick, "/src/web");
    expect(field).toHaveValue("/src/web");
    await user.click(p.getByRole("button", { name: "Review and draft" }));
    expect(draftIntake).toHaveBeenCalledWith(3, { repo: "/src/web" });
  });

  it("shows a refused review", async () => {
    const user = userEvent.setup();
    const p = open({ ...stage(status("indexed"), undrafted, []), draftIntake: async () => Promise.reject(new ApiError(400, "drafting needs the repo its tickets are for")) });
    await user.type(await p.findByLabelText("Repo"), "web");
    await user.click(p.getByRole("button", { name: "Review and draft" }));
    expect(await p.findByRole("alert")).toHaveTextContent("drafting needs the repo");
  });

  it("answers the questions in place, then reads the intake again", async () => {
    const user = userEvent.setup();
    const calls = stage(status("waiting"), undrafted, []);
    const answerDecision = vi.fn(async () => ({ ...question, state: "answered", answer: 1, answered_by: "naresh" }));
    const p = open({ ...calls, answerDecision });
    const list = await p.findByRole("list", { name: "Questions" });
    const [first, second] = within(list).getAllByRole("article");
    expect(second).toBeDefined();
    expect(calls.intakeStatus).toHaveBeenCalledTimes(1);
    if (!first) throw new Error("no question shown");
    expect(within(first).getByText("Do refunds count against the totals?")).toBeInTheDocument();
    await user.click(within(first).getByRole("button", { name: "Decide option 1: Yes, net of refunds" }));
    await user.click(within(first).getByRole("button", { name: "Decide option 1" }));
    expect(answerDecision).toHaveBeenCalledWith(21, { option: "1", note: "" });
    await vi.waitFor(() => expect(calls.intakeStatus).toHaveBeenCalledTimes(2));
  });

  it("links a question already asked in the tracker, and shows an answer there that names no option", async () => {
    const linked: PersonDecision = {
      ...question,
      tracker_key: "XY-4037",
      tracker_url: "https://jira.example/browse/XY-4037",
      tracker_answer: "it depends on the market",
      tracker_answer_by: "Pat",
    };
    const p = open(stage(status("waiting", { open: 1, questions: [linked] }), undrafted, []));
    const list = await p.findByRole("list", { name: "Questions" });
    expect(within(list).getByRole("link", { name: "XY-4037" })).toHaveAttribute("href", "https://jira.example/browse/XY-4037");
    const said = within(list).getByRole("note", { name: "Answer in the tracker" });
    expect(said).toHaveTextContent("Pat answered in XY-4037: “it depends on the market”");
    expect(said).toHaveTextContent("names none of the options; pick the one it means");
  });

  it("says a single question in the singular", async () => {
    const p = open(stage(status("waiting", { open: 1, questions: [question] }), undrafted, []));
    expect(await p.findByRole("status", { name: "Stage" })).toHaveTextContent("Waiting on 1 question");
  });

  it("shows clauses not carried yet before drafting", async () => {
    const p = open(stage(status("indexed"), undrafted, []));
    const rows = within(await p.findByRole("table", { name: "Ledger" })).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(3);
    expect(rows[2]).toHaveTextContent("Not carried yet");
  });

  it("shows the ledger as a table of clauses and the draft carrying each", async () => {
    const p = open(stage(status("drafted"), ledger(), [draft]));
    const table = await p.findByRole("table", { name: "Ledger" });
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(3);
    expect(rows[0]).toHaveTextContent("4.2.1.s1");
    expect(rows[0]).toHaveTextContent("The account page shows invoice totals.");
    expect(rows[0]).toHaveTextContent("Carried");
    expect(rows[0]).toHaveTextContent("Show invoice totals on the account page");
    expect(rows[1]).toHaveTextContent("Scope: Only paid invoices count.");
    expect(rows[2]).toHaveTextContent("Deferred");
    expect(rows[2]).toHaveTextContent("phase 2");
  });

  it("edits a draft's title and criteria", async () => {
    const user = userEvent.setup();
    const editDraft = vi.fn(async () => ({ ...draft, summary: "Invoice totals" }));
    const p = open({ ...stage(status("drafted"), ledger(), [draft]), editDraft });
    const drafts = await p.findByRole("list", { name: "Drafts" });
    await user.click(within(drafts).getByRole("button", { name: "Edit Show invoice totals on the account page" }));
    const title = within(drafts).getByLabelText("Title");
    await user.clear(title);
    await user.type(title, "Invoice totals");
    const criteria = within(drafts).getByLabelText("Acceptance criteria");
    await user.clear(criteria);
    await user.type(criteria, "Totals show{Enter}{Enter}Paid only");
    await user.click(within(drafts).getByRole("button", { name: "Save" }));
    expect(editDraft).toHaveBeenCalledWith(3, "d1", { title: "Invoice totals", criteria: ["Totals show", "Paid only"], description: "" });
    expect(await within(drafts).findByRole("heading", { name: "Invoice totals" })).toBeInTheDocument();
  });

  it("drops and approves drafts", async () => {
    const user = userEvent.setup();
    const dropDraft = vi.fn(async () => ({ ...draft, state: "dropped" as const }));
    const approveDraft = vi.fn(async () => ({ ...draft, state: "approved" as const }));
    const p = open({ ...stage(status("drafted"), ledger(), [draft]), dropDraft, approveDraft });
    const drafts = await p.findByRole("list", { name: "Drafts" });
    await user.click(within(drafts).getByRole("button", { name: `Approve ${draft.summary}` }));
    expect(approveDraft).toHaveBeenCalledWith(3, "d1");
    expect(await within(drafts).findByText("Approved")).toBeInTheDocument();
    await user.click(within(drafts).getByRole("button", { name: `Drop ${draft.summary}` }));
    expect(dropDraft).toHaveBeenCalledWith(3, "d1");
    expect(await within(drafts).findByText("Dropped")).toBeInTheDocument();
  });

  it("reads the intake again when the last decision creates the tickets", async () => {
    const user = userEvent.setup();
    const calls = stage(status("drafted"), ledger(), [draft]);
    const p = open({ ...calls, approveDraft: async () => created });
    calls.intakeDrafts.mockResolvedValue([created]);
    calls.intakeLedger.mockResolvedValue(ledger("DEV-40"));
    await user.click(await p.findByRole("button", { name: `Approve ${draft.summary}` }));
    expect(await p.findByRole("status", { name: "Stage" })).toHaveTextContent("Tickets created");
  });

  it("shows a refused draft change", async () => {
    const user = userEvent.setup();
    const p = open({ ...stage(status("drafted"), ledger(), [draft]), approveDraft: async () => Promise.reject(new ApiError(409, "draft d1 is in the tracker")) });
    const drafts = await p.findByRole("list", { name: "Drafts" });
    await user.click(within(drafts).getByRole("button", { name: /^Approve/ }));
    expect(await p.findByRole("alert")).toHaveTextContent("draft d1 is in the tracker");
  });

  it("approves all after confirming the count and the epic, creating every waiting and approved draft and leaving the dropped one", async () => {
    const user = userEvent.setup();
    const waiting2 = { ...draft, id: "d2", summary: "Paid only" };
    const dropped = { ...draft, id: "d3", summary: "Exports", state: "dropped" as const };
    const approved = { ...draft, id: "d4", summary: "Refunds", state: "approved" as const };
    const calls = stage(status("drafted"), ledger(), [draft, waiting2, dropped, approved]);
    const after = [created, { ...waiting2, state: "created" as const, ticket: "DEV-41" }, dropped, { ...approved, state: "created" as const, ticket: "DEV-42" }];
    const approveIntake = vi.fn(async () => {
      calls.intakeDrafts.mockResolvedValue(after);
      return { epic: "DEV-10", drafts: after, created: ["DEV-40", "DEV-41", "DEV-42"], held: [], plan: "afm plan" };
    });
    const p = open({ ...calls, approveIntake });
    await user.click(await p.findByRole("button", { name: "Approve all" }));
    const ask = p.getByRole("alertdialog", { name: "Create 3 tickets in DEV-10?" });
    expect(approveIntake).not.toHaveBeenCalled();
    await user.click(within(ask).getByRole("button", { name: "Cancel" }));
    expect(p.queryByRole("alertdialog")).not.toBeInTheDocument();

    await user.click(p.getByRole("button", { name: "Approve all" }));
    await user.click(within(p.getByRole("alertdialog")).getByRole("button", { name: "Create 3 tickets" }));
    expect(approveIntake).toHaveBeenCalledWith(3);
    expect(await p.findByRole("status", { name: "Approve all" })).toHaveTextContent("Created DEV-40, DEV-41, DEV-42.");
    const drafts = p.getByRole("list", { name: "Drafts" });
    expect(within(drafts).getByRole("heading", { name: "Exports" }).closest("li")).toHaveTextContent("Dropped");
    expect(p.queryByRole("button", { name: "Approve all" })).not.toBeInTheDocument();
  });

  it("shows a ledger flag with its criterion and why", async () => {
    const flagged = ledger();
    const why = 'the criterion keeps "Totals" as it is, where the clause changes it';
    flagged.rows = flagged.rows.map((r, i) => (i === 0 ? { ...r, flags: [{ draft: "d1", criterion: "Totals stay unchanged", clause: totals.id, why }] } : r));
    const p = open({ ...stage(status("drafted"), flagged, [draft]) });
    const row = (await p.findByRole("table", { name: "Ledger" })).querySelector("tbody tr");
    expect(row).toHaveTextContent('Flagged: d1 "Totals stay unchanged": the criterion keeps "Totals" as it is, where the clause changes it');
  });

  it("offers approve all only while a draft waits", async () => {
    const p = open({ ...stage(status("drafted"), ledger(), [{ ...draft, state: "approved" }, { ...draft, id: "d2", summary: "Exports", state: "dropped" }]) });
    await p.findByRole("list", { name: "Drafts" });
    expect(p.queryByRole("button", { name: "Approve all" })).not.toBeInTheDocument();
  });

  it("shows which drafts approve all held and why", async () => {
    const user = userEvent.setup();
    const held = { ...draft, id: "d2", summary: "Paid only", state: "held" as const, ticket: "DEV-41", problem: "its criteria did not read back" };
    const calls = stage(status("drafted"), ledger(), [draft, { ...draft, id: "d2", summary: "Paid only" }]);
    const approveIntake = vi.fn(async () => ({ epic: "DEV-10", drafts: [created, held], created: ["DEV-40"], held: [held], plan: "afm plan" }));
    const p = open({ ...calls, approveIntake });
    await user.click(await p.findByRole("button", { name: "Approve all" }));
    await user.click(p.getByRole("button", { name: "Create 2 tickets" }));
    const result = await p.findByRole("status", { name: "Approve all" });
    expect(result).toHaveTextContent("Created DEV-40.");
    expect(result).toHaveTextContent("Held DEV-41 (Paid only): its criteria did not read back");
  });

  it("shows a failed approve all, and reads the intake again for what was created", async () => {
    const user = userEvent.setup();
    const calls = stage(status("drafted"), ledger(), [draft, { ...draft, id: "d2", summary: "Paid only" }]);
    const approveIntake = vi.fn(async () => {
      calls.intakeDrafts.mockResolvedValue([created, { ...draft, id: "d2", summary: "Paid only", state: "approved" }]);
      return Promise.reject(new ApiError(502, "create d2: the tracker refused"));
    });
    const p = open({ ...calls, approveIntake });
    await user.click(await p.findByRole("button", { name: "Approve all" }));
    await user.click(p.getByRole("button", { name: "Create 2 tickets" }));
    expect(await p.findByRole("alert")).toHaveTextContent("create d2: the tracker refused");
    const drafts = p.getByRole("list", { name: "Drafts" });
    expect(await within(drafts).findByRole("link", { name: "DEV-40" })).toBeInTheDocument();
  });

  it("shows created tickets, linked, with nothing left to change", async () => {
    const p = open({ ...stage(status("drafted"), ledger("DEV-40"), [created, { ...draft, id: "d2", summary: "Exports", state: "dropped" }]) });
    expect(await p.findByRole("status", { name: "Stage" })).toHaveTextContent("Tickets created in the tracker: DEV-40");
    const table = p.getByRole("table", { name: "Ledger" });
    expect(within(table).getAllByRole("link", { name: "DEV-40" })[0]).toHaveAttribute("href", "#/work?ticket=DEV-40");
    expect(p.queryByRole("button", { name: /^Approve|^Drop|^Edit/ })).not.toBeInTheDocument();
  });

  describe("planning the created tickets by repo", () => {
    // An epic with 19 tickets for one repo and 6 for another.
    const keys = (from: number, n: number) => Array.from({ length: n }, (_, i) => `ORBIT-${from + i}`);
    const ss = keys(1, 19);
    const web = keys(20, 6);
    const createdFor = (repo: string) => (key: string) => ({ ...created, id: `d-${key}`, summary: `Work ${key}`, repo, ticket: key });
    const orbit = [...ss.map(createdFor("core-services")), ...web.map(createdFor("globex-web"))];
    const ssProject: Project = { name: "ss", options: { GitHubRepo: "acme/core-services", Repo: "/src/core-services" } };
    const webProject: Project = { name: "web-app", options: { GitHubRepo: "acme/globex-web" } };
    const startRun = () => {
      let next = 30;
      return vi.fn(async () => ({ id: next++, epic: "DEV-10", state: "planning" }));
    };
    const group = (p: ReturnType<typeof open>, repo: string) => p.findByRole("group", { name: repo });

    it("starts one run per repo, each from a project of that repo, with that repo's tickets", async () => {
      const user = userEvent.setup();
      const run = startRun();
      const p = open({ ...stage(status("drafted"), ledger(), orbit), projects: async () => [project, webProject, ssProject], startRun: run });
      const ssGroup = await group(p, "core-services");
      expect(ssGroup).toHaveTextContent("19 of 19 tickets picked");
      expect(within(ssGroup).getAllByRole("checkbox").every((c) => (c as HTMLInputElement).checked)).toBe(true);
      expect(within(ssGroup).getByRole("checkbox", { name: "ORBIT-1 Work ORBIT-1" })).toBeChecked();
      // Only the projects whose repo matches are offered.
      const ssPick = await within(ssGroup).findByRole("combobox", { name: "Project for core-services" });
      expect(within(ssPick).getAllByRole("option").map((o) => o.textContent)).toEqual(["ss"]);
      expect(await group(p, "globex-web")).toHaveTextContent("6 of 6 tickets picked");
      await user.click(p.getByRole("button", { name: "Plan 25 tickets" }));
      expect(run).toHaveBeenCalledTimes(2);
      expect(run).toHaveBeenCalledWith({ ProjectName: "ss", Project: "DEV-10", Tickets: ss });
      expect(run).toHaveBeenCalledWith({ ProjectName: "web-app", Project: "DEV-10", Tickets: web });
      expect(await p.findByRole("link", { name: "Open run 30's plan" })).toHaveAttribute("href", "#/needs?plan=30");
      expect(p.getByRole("link", { name: "Open run 31's plan" })).toHaveAttribute("href", "#/needs?plan=31");
    });

    it("leaves unticked tickets out, and a repo with none ticked starts nothing", async () => {
      const user = userEvent.setup();
      const run = startRun();
      const p = open({ ...stage(status("drafted"), ledger(), orbit), projects: async () => [ssProject, webProject], startRun: run });
      const ssGroup = await group(p, "core-services");
      await user.click(within(ssGroup).getByRole("checkbox", { name: "ORBIT-2 Work ORBIT-2" }));
      await user.click(within(ssGroup).getByRole("checkbox", { name: "ORBIT-19 Work ORBIT-19" }));
      expect(ssGroup).toHaveTextContent("17 of 19 tickets picked");
      const webGroup = await group(p, "globex-web");
      for (const box of within(webGroup).getAllByRole("checkbox")) await user.click(box);
      await user.click(p.getByRole("button", { name: "Plan 17 tickets" }));
      expect(run).toHaveBeenCalledTimes(1);
      expect(run).toHaveBeenCalledWith({ ProjectName: "ss", Project: "DEV-10", Tickets: ss.filter((k) => k !== "ORBIT-2" && k !== "ORBIT-19") });
    });

    it("says a repo has no project, links to make one, and never plans its tickets into another repo's run", async () => {
      const user = userEvent.setup();
      const run = startRun();
      const p = open({ ...stage(status("drafted"), ledger(), orbit), projects: async () => [ssProject, project], startRun: run });
      const webGroup = await group(p, "globex-web");
      expect(webGroup).toHaveTextContent("No kept project has the repo globex-web");
      expect(within(webGroup).getByRole("link", { name: "Keep a project for globex-web" })).toHaveAttribute("href", "#/setup?section=repos&add=globex-web");
      expect(within(webGroup).queryByRole("combobox")).not.toBeInTheDocument();
      await user.click(await p.findByRole("button", { name: "Plan 19 tickets" }));
      expect(run).toHaveBeenCalledTimes(1);
      expect(run).toHaveBeenCalledWith({ ProjectName: "ss", Project: "DEV-10", Tickets: ss });
    });

    it("starts one run for every repo when a kept project holds them all", async () => {
      const user = userEvent.setup();
      const run = startRun();
      const both: Project = {
        name: "orbit",
        options: { GitHubRepo: "acme/core-services", Repo: "/src/core-services", OtherRepos: [{ GitHubRepo: "acme/globex-web", Repo: "/src/globex-web" }] },
      };
      const p = open({ ...stage(status("drafted"), ledger(), orbit), projects: async () => [ssProject, both, webProject], startRun: run });
      const pick = await p.findByRole("combobox", { name: "Project for every repo" });
      expect(within(pick).getAllByRole("option").map((o) => o.textContent)).toEqual(["orbit"]);
      expect(p.queryByRole("combobox", { name: "Project for core-services" })).not.toBeInTheDocument();
      const webGroup = await group(p, "globex-web");
      await user.click(within(webGroup).getByRole("checkbox", { name: "ORBIT-25 Work ORBIT-25" }));
      await user.click(p.getByRole("button", { name: "Plan 24 tickets" }));
      expect(run).toHaveBeenCalledTimes(1);
      expect(run).toHaveBeenCalledWith({ ProjectName: "orbit", Project: "DEV-10", Tickets: [...ss, ...web.filter((k) => k !== "ORBIT-25")] });
      expect(await p.findByText(/^Run 30 is planning core-services, globex-web:/)).toHaveTextContent("ORBIT-24.");
      expect(p.getByRole("link", { name: "Open run 30's plan" })).toHaveAttribute("href", "#/needs?plan=30");
    });

    it("starts nothing when no repo has a project", async () => {
      const run = startRun();
      const p = open({ ...stage(status("drafted"), ledger("DEV-40"), [created]), projects: async () => [], startRun: run });
      expect(await p.findByRole("link", { name: "Keep a project for web" })).toHaveAttribute("href", "#/setup?section=repos&add=web");
      expect(p.getByRole("button", { name: "Plan 0 tickets" })).toBeDisabled();
      expect(run).not.toHaveBeenCalled();
    });
  });

  it("says an unknown intake is not there", async () => {
    const p = open({ ...stage(status("indexed"), undrafted, []), intakeStatus: async () => Promise.reject(new ApiError(404, "intake 8: not found")) }, 8);
    expect(await p.findByRole("alert")).toHaveTextContent("Intake 8 could not be read: intake 8: not found");
  });
});
