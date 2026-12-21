import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import { ApiError, type ApiClient } from "@/api/client";
import { noProjectCalls } from "@/test/client";
import type { EventOptions } from "@/api/events";
import type { AfmEvent, OutputItem } from "@/api/types";
import { answered, applied, run44 } from "../decisions/fixture";
import { builderOutput, events, run, sessions, ticket, tracker } from "./fixture";

// The page reads a recorded run: the fake client answers with it and the
// fake stream replays its events, then sends any a test adds.
function setup(over: Partial<ApiClient> = {}) {
  const listeners: EventOptions[] = [];
  const output: Record<string, OutputItem[]> = { "s-b1": builderOutput.slice(0, 4), "s-q1": [], "s-r1": [] };
  const client: ApiClient = {
    server: async () => ({ name: "studio", version: "v0.1.30", ui: true }),
    setup: async () => ({ server: "", pack: "", items: [] }),
    runs: async () => [{ run, tickets: 1, merged: 0 }],
    runStatus: async () => ({ run, tickets: [ticket], text: "" }),
    report: async () => Promise.reject(new Error("not used")),
    projects: async () => [],
    startRun: async () => run,
    makePlan: async () => Promise.reject(new Error("not used")),
    inbox: async () => [],
    resources: async () => ({ run_id: 4, at: "" }),
    stopRun: async () => run,
    continueRun: async () => run,
    ticket: vi.fn(async () => ticket),
    ticketTracker: async () => tracker,
    ticketAgents: async () => sessions,
    agentOutput: vi.fn(async (session: string, after = 0) => {
      const items = (output[session] ?? []).filter((i) => i.id > after);
      return { session, items, next: items.at(-1)?.id ?? after, more: false };
    }),
    runResources: async () => ({ run_id: 4, tickets: [{ ticket: "DEV-12", peak_memory_bytes: 1.6 * 2 ** 30 }] }),
    say: vi.fn(async (to: string, body: string) => ({ id: 1, from: "operator", to, body, sent: "" })),
    runPlan: async () => Promise.reject(new Error("not used")),
    approvePlan: async () => Promise.reject(new Error("not used")),
    rejectPlan: async () => Promise.reject(new Error("not used")),
    dismissPlan: async () => Promise.reject(new Error("not used")),
    movePlanTicket: async () => Promise.reject(new Error("not used")),
    decisions: async () => Promise.reject(new Error("not used")),
    merge: async () => Promise.reject(new Error("not used")),
    resume: async () => Promise.reject(new Error("not used")),
    rework: async () => Promise.reject(new Error("not used")),
    dismissInbox: async () => Promise.reject(new Error("not used")),
    runLog: async () => Promise.reject(new Error("not used")),
    ...noProjectCalls,
    ...over,
  };
  const subscribe = (o: EventOptions) => {
    listeners.push(o);
    for (const e of events) o.onEvent(e);
    return () => {};
  };
  const send = (e: AfmEvent) => act(() => listeners.forEach((l) => l.onEvent(e)));
  window.location.hash = "#/work?ticket=DEV-12&run=4";
  render(<App client={client} events={subscribe} />);
  return { client, send, output };
}

// The ticket opens in a side panel over Work, which says beside it that
// this server has no Work to read.
const panel = () => within(screen.getByRole("dialog", { name: "Ticket DEV-12" }));

// building is the ticket while its builder works, before its pull request;
// held is it once afm holds it.
const building = { ...ticket, state: "building", pr: undefined, merge_commit: undefined, message: { to: "builder-DEV-12", working: "builder" } };
const held = { ...ticket, state: "held", merge_commit: undefined, message: { to: "builder-DEV-12", reason: "the builder is not running; the ticket is held" } };

const tab = async (name: string) => userEvent.setup().click(await screen.findByRole("tab", { name }));

describe("ticket page", () => {
  beforeEach(() => {
    window.location.hash = "";
  });

  it("links the pull request in the ticket's own repo, and names that repo", async () => {
    setup({ ticket: vi.fn(async () => ({ ...ticket, repo: "acme/web" })) });
    const head = await screen.findByRole("region", { name: "DEV-12" });
    expect(within(head).getByRole("link", { name: "#214" })).toHaveAttribute("href", "https://github.com/acme/web/pull/214");
    expect(within(head).getByRole("link", { name: "View merged pull request" })).toHaveAttribute("href", "https://github.com/acme/web/pull/214");
    expect(head).toHaveTextContent("Repo acme/web");
  });

  it("says a ticket a resume moved to a new run is there, with its state there, linking its page in that run", async () => {
    setup({ ticket: vi.fn(async () => ({ ...ticket, state: "moved", moved_to: 9, moved_state: "building", pr: undefined, merge_commit: undefined })) });
    const head = await screen.findByRole("region", { name: "DEV-12" });
    expect(within(head).getByText("Moved")).toBeInTheDocument();
    expect(head).toHaveTextContent("Moved to run 9, where it is building.");
    expect(within(head).getByRole("link", { name: "Open it in run 9" })).toHaveAttribute("href", "#/work?ticket=DEV-12&run=9");
  });

  it("heads the page with the ticket, its pull request, branch and merge commit", async () => {
    setup();
    const head = await screen.findByRole("region", { name: "DEV-12" });
    expect(within(head).getByRole("heading", { level: 1 })).toHaveTextContent("fix(billing): a refunded invoice keeps its original tax line");
    expect(within(head).getByText("Merged")).toBeInTheDocument();
    expect(within(head).getByText("Tracker: Done")).toBeInTheDocument();
    expect(within(head).getByRole("link", { name: "#214" })).toHaveAttribute("href", "https://github.com/acme/billing/pull/214");
    expect(within(head).getByText("afm/dev-12-refund-tax-line")).toBeInTheDocument();
    expect(within(head).getByText("4f2c9e1")).toBeInTheDocument();
    expect(within(head).getByRole("link", { name: "Open in tracker" })).toHaveAttribute("href", "https://linear.app/acme/issue/DEV-12");
    expect(screen.getByRole("link", { name: "Work" })).toHaveAttribute("aria-current", "page");
  });

  it("offers a finished, merged ticket its merged pull request and no message", async () => {
    setup();
    const head = await screen.findByRole("region", { name: "DEV-12" });
    expect(within(head).getByRole("link", { name: "View merged pull request" })).toHaveAttribute("href", "https://github.com/acme/billing/pull/214");
    expect(within(head).queryByRole("link", { name: "Open pull request" })).not.toBeInTheDocument();
    expect(within(head).queryByRole("button", { name: "Message the builder" })).not.toBeInTheDocument();
    expect(within(head).getByText("No message: the builder is not running; run 4 is finished.")).toBeInTheDocument();
    expect(within(head).queryByRole("button", { name: /Resume with a note/ })).not.toBeInTheDocument();
    expect(within(head).queryByRole("button", { name: "Send back to builder" })).not.toBeInTheDocument();
  });

  it("offers an open pull request on a ticket in review", async () => {
    setup({
      ticket: vi.fn(async () => ({
        ...ticket, state: "review", merge_commit: undefined,
        message: { to: "builder-DEV-12", reason: "the builder is not running; its pull request is open and waits for a person" },
      })),
    });
    const head = await screen.findByRole("region", { name: "DEV-12" });
    expect(within(head).getByRole("link", { name: "Open pull request" })).toHaveAttribute("href", "https://github.com/acme/billing/pull/214");
    expect(within(head).queryByRole("link", { name: "View merged pull request" })).not.toBeInTheDocument();
  });

  it("sends a ticket in review back to its builder with a note, only once the person clicks", async () => {
    const user = userEvent.setup();
    const rework = vi.fn(async (key: string, _run: number, o: { note: string }) => ({ ticket: key, run_id: 4, pr: 214, by: "afm ui", note: o.note, round: 1, rounds: 2 }));
    setup({ ticket: vi.fn(async () => ({ ...ticket, state: "review", merge_commit: undefined })), rework });
    const head = await screen.findByRole("region", { name: "DEV-12" });
    await user.click(within(head).getByRole("button", { name: "Send back to builder" }));
    await user.type(screen.getByRole("textbox", { name: "Note for the builder" }), "rename the flag to --in");
    expect(rework).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Send back" }));
    expect(rework).toHaveBeenCalledWith("DEV-12", 4, { note: "rename the flag to --in" });
    expect(await screen.findByRole("status")).toHaveTextContent("Sent back: pull request #214 gets round 1 of 2");
  });

  it("says why afm refused to send a pull request back", async () => {
    const user = userEvent.setup();
    const rework = vi.fn(async () => Promise.reject(new ApiError(409, "DEV-12's pull request 214 is merged")));
    setup({ ticket: vi.fn(async () => ({ ...ticket, state: "review", merge_commit: undefined })), rework });
    await user.click(await screen.findByRole("button", { name: "Send back to builder" }));
    await user.type(screen.getByRole("textbox", { name: "Note for the builder" }), "too late");
    await user.click(screen.getByRole("button", { name: "Send back" }));
    expect(await panel().findByRole("alert")).toHaveTextContent("Not sent back: DEV-12's pull request 214 is merged");
  });

  it("offers no send back before there is a pull request", async () => {
    setup({ ticket: vi.fn(async () => building) });
    const head = await screen.findByRole("region", { name: "DEV-12" });
    expect(within(head).queryByRole("button", { name: "Send back to builder" })).not.toBeInTheDocument();
  });

  it("messages the builder through afm while it works, saying who it reaches", async () => {
    const user = userEvent.setup();
    const { client } = setup({ ticket: vi.fn(async () => building) });
    const head = await screen.findByRole("region", { name: "DEV-12" });
    expect(within(head).queryByRole("link", { name: /pull request/ })).not.toBeInTheDocument();
    expect(within(head).getByText("The builder is working: builder-DEV-12 reads a message at its next step.")).toBeInTheDocument();
    await user.click(within(head).getByRole("button", { name: "Message the builder" }));
    await user.type(screen.getByRole("textbox", { name: "Message to builder-DEV-12" }), "use the existing migration helper");
    await user.click(screen.getByRole("button", { name: "Send" }));
    expect(client.say).toHaveBeenCalledWith("builder-DEV-12", "use the existing migration helper", 4);
    expect(await screen.findByRole("status")).toHaveTextContent("Sent to builder-DEV-12.");
    expect(screen.queryByRole("button", { name: /Resume with a note/ })).not.toBeInTheDocument();
  });

  it("says a message waits for the builder while QA works", async () => {
    setup({ ticket: vi.fn(async () => ({ ...building, message: { to: "builder-DEV-12", working: "qa" } })) });
    const head = await screen.findByRole("region", { name: "DEV-12" });
    expect(within(head).getByRole("button", { name: "Message the builder" })).toBeInTheDocument();
    expect(within(head).getByText("QA is working: builder-DEV-12 reads a message only if the work goes back to it.")).toBeInTheDocument();
  });

  it("says why a message was not sent", async () => {
    const user = userEvent.setup();
    setup({ ticket: vi.fn(async () => building), say: async () => Promise.reject(new ApiError(409, "not sent to builder-DEV-12: the ticket is held")) });
    await user.click(await screen.findByRole("button", { name: "Message the builder" }));
    await user.type(screen.getByRole("textbox", { name: "Message to builder-DEV-12" }), "hi");
    await user.click(screen.getByRole("button", { name: "Send" }));
    expect(await panel().findByRole("alert")).toHaveTextContent("Not sent: not sent to builder-DEV-12: the ticket is held");
  });

  it("offers a held ticket Resume with a note instead of a message, saying why", async () => {
    setup({ ticket: vi.fn(async () => held) });
    const head = await screen.findByRole("region", { name: "DEV-12" });
    expect(await within(head).findByRole("button", { name: "Resume with a note" })).toBeInTheDocument();
    expect(within(head).queryByRole("button", { name: "Message the builder" })).not.toBeInTheDocument();
    expect(within(head).getByText("No message: the builder is not running; the ticket is held.")).toBeInTheDocument();
  });

  it("resumes a held ticket with a note for its builder", async () => {
    const user = userEvent.setup();
    const resume = vi.fn(async (key: string, _run: number, o: { note?: string }) => ({ ticket: key, run_id: 4, by: "afm ui", note: o.note, status: "Todo" }));
    setup({ ticket: vi.fn(async () => ({ ...ticket, state: "held" })), resume });
    await user.click(await screen.findByRole("button", { name: "Resume with a note" }));
    await user.type(screen.getByRole("textbox", { name: "Note for the builder" }), "the key is in the vault now");
    await user.click(screen.getByRole("button", { name: "Resume" }));
    expect(resume).toHaveBeenCalledWith("DEV-12", 4, { note: "the key is in the vault now", confirm: false });
    expect(await screen.findByRole("status")).toHaveTextContent("Resumed: DEV-12 is back in Todo");
  });

  it("says which run builds a resumed ticket again on its approved plan, or why it waits for a new plan", async () => {
    for (const [res, want] of [
      [{ rerun: 9 }, "Resumed: afm started run 9 to build DEV-12 again on its approved plan."],
      [{ replan: "its criteria changed since run 4's plan was approved" }, "waits for the next plan, since its criteria changed"],
      [{ waived: "Waived by a person: ci.yml (CI change not asked for)." }, "the next run picks it up. Waived by a person: ci.yml"],
      // A resume past an open decision says which it answered.
      [
        { answered: "Answered decision 3 (Keep the retry) as applied with option 1, Drop it." },
        "the next run picks it up. Answered decision 3 (Keep the retry) as applied",
      ],
    ] as const) {
      const user = userEvent.setup();
      const resume = vi.fn(async (key: string) => ({ ticket: key, run_id: 4, by: "afm ui", status: "Todo", ...res }));
      setup({ ticket: vi.fn(async () => ({ ...ticket, state: "held" })), resume });
      await user.click(await screen.findByRole("button", { name: "Resume with a note" }));
      await user.click(screen.getByRole("button", { name: "Resume" }));
      expect(await screen.findByRole("status")).toHaveTextContent(want);
      cleanup();
    }
  });

  it("names what a waiting ticket waits for, and asks before resuming it", async () => {
    const user = userEvent.setup();
    const resume = vi.fn(async (key: string) => ({ ticket: key, run_id: 4, by: "afm ui", status: "Todo" }));
    setup({ ticket: vi.fn(async () => ({ ...ticket, state: "held", waits_for: "waiting for DEV-8 to merge" })), resume });
    await user.click(await screen.findByRole("button", { name: "Resume with a note (waiting for DEV-8 to merge)" }));
    await user.click(screen.getByRole("button", { name: "Resume" }));
    expect(resume).not.toHaveBeenCalled();
    expect(screen.getByRole("alertdialog")).toHaveTextContent("DEV-12 is waiting for DEV-8 to merge. Resume it anyway?");
    await user.click(screen.getByRole("button", { name: "Resume anyway" }));
    expect(resume).toHaveBeenCalledWith("DEV-12", 4, { note: "", confirm: true });
  });

  it("shows the timeline first, each step with its time and what happened", async () => {
    setup();
    expect(await screen.findByRole("tab", { name: "Timeline", selected: true })).toBeInTheDocument();
    const list = await screen.findByRole("list", { name: "Timeline" });
    const steps = within(list).getAllByRole("listitem");
    expect(steps[0]).toHaveTextContent("Run 4 started");
    expect(steps.at(-1)).toHaveTextContent("Merged");
    expect(steps.at(-1)).toHaveTextContent("merged #214 (squash) as 4f2c9e1");
    expect(within(list).getByText("Fix round 2")).toBeInTheDocument();
    expect(within(list).getByText("Base merged")).toBeInTheDocument();
    for (const s of steps) expect(s.querySelector("time")?.getAttribute("datetime")).toBeTruthy();
  });

  it("adds a step live when its event arrives", async () => {
    const { send } = setup();
    const list = await screen.findByRole("list", { name: "Timeline" });
    send({ id: 900, run_id: 4, kind: "stalled", subject: "DEV-12", body: '{"reason":"builder reported blocked: no key"}', at: "2026-11-28T01:00:00Z" });
    expect(await within(list).findByText("builder reported blocked: no key")).toBeInTheDocument();
  });

  it("feature 26: lists each agent session and opens its output, live while it works", async () => {
    const user = userEvent.setup();
    const { send, output, client } = setup();
    await tab("Agents");
    const builder = await screen.findByRole("article", { name: "Builder" });
    expect(builder).toHaveTextContent("4 turns");
    expect(builder).toHaveTextContent("$17.50");
    expect(builder).toHaveTextContent("37,863 output tokens");
    expect(screen.getByRole("article", { name: "QA" })).toHaveTextContent("$3.19");
    await user.click(within(builder).getByRole("button", { name: "View output" }));
    const out = await screen.findByRole("log", { name: "Output of Builder" });
    expect(await within(out).findByText("Reading the refund path.")).toBeInTheDocument();
    expect(within(out).getByText("Edit internal/billing/refund.go")).toBeInTheDocument();
    expect(within(out).getByText("$ go test -race ./internal/billing/")).toBeInTheDocument();

    output["s-b1"] = builderOutput;
    send({ id: 901, run_id: 4, kind: "agent_turn_end", subject: "builder-DEV-12", body: '{"agent":"builder-DEV-12","ticket":"DEV-12","kind":"turn_end"}', at: "2026-11-28T01:00:00Z" });
    expect(await within(out).findByText("Done: the refund copies the original invoice's tax line.")).toBeInTheDocument();
    expect(client.agentOutput).toHaveBeenLastCalledWith("s-b1", 32);
  });

  it("shows each CI round with its head, failed checks and what afm did", async () => {
    setup();
    await tab("CI");
    const table = await screen.findByRole("table", { name: "CI rounds" });
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows.map((r) => within(r).getAllByRole("cell").map((c) => c.textContent))).toEqual([
      ["0", "a17e3c2", "Requirements review", "Rerun once: its log names no changed file"],
      ["1", "a17e3c2", "Requirements review", "Fix round: a review check failed again"],
      ["2", "c4b92f0", "Integration Tests", "Fix round: failed after a rerun"],
      ["Done", "e05d71b", "None", "Every check passed"],
    ]);
  });

  it("shows every check the last CI verdict counted, and the ignored ones", async () => {
    setup();
    await tab("CI");
    const table = await screen.findByRole("table", { name: "CI checks" });
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows.map((r) => within(r).getAllByRole("cell").map((c) => c.textContent))).toEqual([
      ["Integration Tests", "Passed", "Counted"],
      ["Swagger specs match annotations", "Passed", "Counted"],
      ["Vercel", "Failed", "Ignored by the pack or project"],
    ]);
  });

  it("says on the CI tab when no check has been reported yet, and for how long", async () => {
    setup({ ticket: vi.fn(async () => ({ ...ticket, ci: "pending", ci_waiting: "waiting for CI: no checks reported yet (4 min)" })) });
    await tab("CI");
    expect(await screen.findByText("waiting for CI: no checks reported yet (4 min)")).toBeInTheDocument();
  });

  it("says on the CI tab why a green pull request is still a draft", async () => {
    setup({ ticket: vi.fn(async () => ({ ...ticket, ci: "passed", draft_wait: "1 must-fix finding" })) });
    await tab("CI");
    expect(await screen.findByText("Still a draft: 1 must-fix finding")).toBeInTheDocument();
  });

  it("shows QA, review and CI findings by severity, with whether each was fixed", async () => {
    setup();
    await tab("Findings");
    const items = within(await screen.findByRole("list", { name: "Findings" })).getAllByRole("listitem");
    expect(items).toHaveLength(4);
    expect(items[0]).toHaveTextContent("Blocking");
    expect(items[0]).toHaveTextContent("QA, round 0");
    expect(items[0]).toHaveTextContent("Fixed in round 1");
    expect(items[3]).toHaveTextContent("Should fix");
    expect(items[3]).toHaveTextContent("Not blocking");
  });

  it("sums up cost by role, the figures and the after-merge steps in the side panel", async () => {
    setup();
    const cost = await screen.findByRole("region", { name: "Cost, at API prices" });
    expect(await within(cost).findByText("$25.41")).toBeInTheDocument();
    expect(within(cost).getByText("Builder").closest("li")).toHaveTextContent("$17.50");
    const glance = screen.getByRole("region", { name: "At a glance" });
    const value = (label: string) => within(glance).getByText(label).nextElementSibling?.textContent;
    expect(value("Time to PR")).toBe("12 min");
    expect(value("Plan to merge")).toBe("1h 48m");
    expect(value("CI fix rounds")).toBe("2");
    expect(value("Reruns")).toBe("1");
    await waitFor(() => expect(value("Peak memory")).toBe("1.6 GB"));
    await waitFor(() => expect(value("Files changed")).toBe("2"));
    const after = screen.getByRole("region", { name: "After merge, by a person" });
    expect(after).toHaveTextContent("Repair the one invoice the bug already changed on staging.");
  });

  it("says when the tracker could not be read, and still shows afm's record", async () => {
    setup({ ticketTracker: async () => ({ key: "DEV-12", title: "the plan's title", reason: "the tracker could not be read: no key" }) });
    const head = await screen.findByRole("region", { name: "DEV-12" });
    expect(await within(head).findByRole("heading", { level: 1, name: "the plan's title" })).toBeInTheDocument();
    expect(within(head).getByText("the tracker could not be read: no key")).toBeInTheDocument();
    expect(within(head).queryByRole("link", { name: "Open in tracker" })).toBeNull();
  });

  it("says when the run has no such ticket", async () => {
    setup({ ticket: async () => Promise.reject(new ApiError(404, "ticket DEV-12 is not in run 4")) });
    expect(await panel().findByRole("alert")).toHaveTextContent("ticket DEV-12 is not in run 4");
  });
});

describe("the decision a held ticket waits for", () => {
  // waiting is the decision as it reaches DEV-12's page: it affects
  // DEV-12 and holds it.
  const waiting = { ...run44, run_id: 4, tickets: ["DEV-11", "DEV-12"], hold: ["DEV-12"] };
  const card = () => screen.findByRole("article", { name: run44.question });

  beforeEach(() => {
    window.location.hash = "";
  });

  it("shows the decision with the same card as the inbox", async () => {
    setup({ ticket: vi.fn(async () => held), ticketDecisions: async () => [waiting] });
    const region = await screen.findByRole("region", { name: "Waits for a decision" });
    const c = await card();
    expect(region).toContainElement(c);
    expect(within(c).getByRole("link", { name: "DEV-11" })).toHaveAttribute("href", "#/work?ticket=DEV-11&run=4");
    expect(within(c).getByText("Recommended")).toBeInTheDocument();
    expect(within(c).getByRole("textbox", { name: /Note/ })).toBeInTheDocument();
  });

  it("answers it from the ticket page after asking once", async () => {
    const user = userEvent.setup();
    const answerDecision = vi.fn(async () => ({ ...answered("browser", 2), tickets: waiting.tickets, hold: waiting.hold }));
    setup({ ticket: vi.fn(async () => held), ticketDecisions: async () => [waiting], answerDecision });
    const c = await card();
    await user.click(within(c).getByRole("button", { name: /^Decide option 2/ }));
    const ask = within(c).getByRole("alertdialog", { name: "Decide option 2?" });
    expect(ask).toHaveTextContent("Keep v2; DEV-138 drops who did each step");
    await user.click(within(ask).getByRole("button", { name: "Decide option 2" }));
    expect(answerDecision).toHaveBeenCalledWith(1, { option: "2", note: "" });
    expect(await within(c).findByRole("status")).toHaveTextContent("Decided by browser: option 2");
  });

  it("shows an answered decision's answer and what afm did, with nothing to decide", async () => {
    setup({ ticketDecisions: async () => [{ ...applied, hold: ["DEV-12"] }] });
    expect(await screen.findByRole("region", { name: "Decision" })).toBeInTheDocument();
    const c = await card();
    expect(within(c).getByRole("status")).toHaveTextContent("Decided by naresh: option 1, Add actor fields as contract v3");
    expect(within(within(c).getByRole("list", { name: "What afm did" })).getAllByRole("listitem")).toHaveLength(3);
    expect(within(c).queryByRole("button", { name: /^Decide/ })).not.toBeInTheDocument();
  });

  it("shows no decision on a ticket nothing holds", async () => {
    setup({ ticketDecisions: async () => [{ ...waiting, hold: [] }] });
    await screen.findByRole("region", { name: "DEV-12" });
    expect(screen.queryByRole("article", { name: run44.question })).not.toBeInTheDocument();
  });
});

// planned is DEV-12 in a run's plan that no run has started building.
const planned = {
  key: "DEV-12",
  run_id: 4,
  state: "planned",
  planned: {
    summary: "fix(billing): a refunded invoice keeps its original tax line",
    criteria: ["the tax line stays", "a refund says so"],
    criteria_source: "description",
    repo: "acme/billing",
    role: "consumer",
    size: "S",
    produces: [],
    consumes: ["billing-api"],
    depends_on: [],
    builds_on: ["DEV-11"],
    waits_for_tickets: ["DEV-11"],
    waits_for_contracts: ["billing-api"],
    builds_on_base: [],
    waits: ["Waits for the billing-api contract, which DEV-11 writes (a contract)", "Waits for DEV-11 to merge: it builds on DEV-11's code (a blocker)"],
    order: 2,
    of: 3,
    url: "https://linear.app/acme/issue/DEV-12",
  },
};

describe("a planned ticket's page", () => {
  beforeEach(() => {
    window.location.hash = "";
  });

  it("shows the plan's view of it, not started, with no message or pull request buttons", async () => {
    setup({
      ticket: vi.fn(async () => planned),
      ticketTracker: async () => ({ key: "DEV-12", reason: "the tracker could not be read: offline" }),
      ticketAgents: async () => [],
    });
    const head = await screen.findByRole("region", { name: "DEV-12" });
    expect(within(head).getByText("Planned")).toBeInTheDocument();
    expect(within(head).getByRole("heading", { level: 1 })).toHaveTextContent("fix(billing): a refunded invoice keeps its original tax line");
    expect(within(head).getByRole("link", { name: "Open in tracker" })).toHaveAttribute("href", "https://linear.app/acme/issue/DEV-12");
    expect(within(head).queryByRole("button", { name: /Message/ })).not.toBeInTheDocument();
    expect(within(head).queryByRole("link", { name: /pull request/ })).not.toBeInTheDocument();
    expect(within(head).queryByRole("button", { name: /Resume/ })).not.toBeInTheDocument();

    const view = screen.getByRole("region", { name: "In the plan" });
    expect(within(view).getByText("2 of 3")).toBeInTheDocument();
    expect(within(view).getByText("acme/billing")).toBeInTheDocument();
    expect(within(view).getByText("Consumer")).toBeInTheDocument();
    expect(within(view).getByText("S")).toBeInTheDocument();
    expect(within(view).getByText("Consumes billing-api")).toBeInTheDocument();
    expect(within(view).getByText("Waits for DEV-11 to merge: it builds on DEV-11's code (a blocker)")).toBeInTheDocument();
    expect(within(view).getByText("Waits for the billing-api contract, which DEV-11 writes (a contract)")).toBeInTheDocument();
    const criteria = within(view).getByRole("list", { name: "Acceptance criteria" });
    expect(within(criteria).getAllByRole("listitem").map((li) => li.textContent)).toEqual(["the tax line stays", "a refund says so"]);
    expect(within(view).getByText(/from the ticket's description/)).toBeInTheDocument();

    expect(screen.getByText("Not started")).toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "Timeline" })).not.toBeInTheDocument();
  });

  it("says why no criteria are shown", async () => {
    const none = {
      ...planned,
      planned: { ...planned.planned, criteria: [], criteria_source: undefined, url: undefined, criteria_reason: "the tracker could not be read: offline" },
    };
    setup({ ticket: vi.fn(async () => none), ticketTracker: async () => ({ key: "DEV-12", reason: "offline" }), ticketAgents: async () => [] });
    const view = await screen.findByRole("region", { name: "In the plan" });
    expect(within(view).getByText("No criteria shown: the tracker could not be read: offline.")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Open in tracker" })).not.toBeInTheDocument();
  });
});
