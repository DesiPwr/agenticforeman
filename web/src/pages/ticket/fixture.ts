import type { AfmEvent, AgentSession, OutputItem, Run, Ticket, TrackerTicket } from "@/api/types";

// A recorded run, shaped as afm's API writes it: ticket DEV-12 from its
// plan lease to its merge, with a second ticket's events mixed in, which
// the page must leave out.

const day = "2026-11-27T";
let id = 0;
function ev(time: string, kind: string, subject: string, body: unknown): AfmEvent {
  id++;
  return { id, run_id: 4, kind, subject, body: typeof body === "string" ? body : JSON.stringify(body), at: `${day}${time}:00Z` };
}

const finding = (severity: string, file: string, line: number, summary: string) => ({ severity, file, line, summary });

// gate is when the ticket's one run of the review gate started.
const gate = `${day}22:40:00Z`;

export const run: Run = { id: 4, epic: "Billing", state: "finished", started_at: `${day}22:30:00Z`, repo: "acme/billing" };

export const events: AfmEvent[] = [
  ev("22:34", "lease_granted", "billing.invoices", { lease: 1, ticket: "DEV-12", by: "plan" }),
  ev("22:34", "lease_granted", "billing.ledger", { lease: 2, ticket: "DEV-13", by: "plan" }),
  ev("22:35", "agent_session", "builder-DEV-12", { agent: "builder-DEV-12", ticket: "DEV-12", kind: "session", session: "s-b1" }),
  ev("22:36", "agent_text", "builder-DEV-12", { agent: "builder-DEV-12", ticket: "DEV-12", kind: "text", text: "Reading the refund path." }),
  ev("22:37", "contract_change_requested", "DEV-12", {
    request: 3, surface: "billing.api", from_version: 1, change: "add a currency to Refund", reason: "a refund needs it", agent: "builder-DEV-12",
  }),
  ev("22:38", "contract_change_accepted", "DEV-12", { request: 3, surface: "billing.api", from_version: 1, to_version: 2, reason: "additive" }),
  ev("22:39", "agent_session", "builder-DEV-13", { agent: "builder-DEV-13", ticket: "DEV-13", kind: "session", session: "s-x" }),
  ev("22:40", "report", "DEV-12", { agent: "builder-DEV-12", ticket: "DEV-12", args: { status: "done", summary: "A refund keeps its original tax line." } }),
  ev("22:41", "qa_findings", "DEV-12", { started: gate, round: 0, findings: [finding("must-fix", "refund.go", 40, "criterion 2: a refund in another currency gets the wrong rate")] }),
  ev("22:44", "qa_findings", "DEV-12", { started: gate, round: 1, findings: [] }),
  ev("22:46", "review_findings", "DEV-12", { started: gate, round: 1, findings: [finding("should-fix", "refund_test.go", 12, "name the currency case's test after the rule")] }),
  ev("23:07", "ci_failed", "DEV-12", { pr: 214, head: "a17e3c2", checks: ["Requirements review"] }),
  ev("23:07", "ci_rerun", "DEV-12", { pr: 214, head: "a17e3c2", checks: ["Requirements review"], why: { "Requirements review": "its log names no changed file" } }),
  ev("23:09", "ci_failed", "DEV-12", { pr: 214, head: "a17e3c2", checks: ["Requirements review"] }),
  ev("23:09", "ci_fix_round", "DEV-12", { pr: 214, head: "a17e3c2", checks: ["Requirements review"], round: 1, why: { "Requirements review": "a review check failed again" } }),
  ev("23:18", "pr_approved", "DEV-12", "pull request 214 approved by github-actions"),
  ev("23:30", "base_merged", "DEV-12", { merge: 1, base: "9e8d7c6", files: ["docs/billing.md"], reviewed: true }),
  ev("23:35", "ci_failed", "DEV-12", { pr: 214, head: "c4b92f0", checks: ["Integration Tests"] }),
  ev("23:45", "ci_fix_round", "DEV-12", { pr: 214, head: "c4b92f0", checks: ["Integration Tests"], round: 2, why: { "Integration Tests": "failed after a rerun" } }),
  ev("00:17", "ci_passed", "DEV-12", { pr: 214, head: "e05d71b" }),
  ev("00:18", "operator_merged", "DEV-12", "merged #214 (squash) as 4f2c9e1"),
].map((e) => (e.at.startsWith(`${day}00:`) ? { ...e, at: e.at.replace(day, "2026-11-28T") } : e));

export const ticket: Ticket = {
  run_id: 4,
  key: "DEV-12",
  state: "done",
  branch: "afm/dev-12-refund-tax-line",
  pr: 214,
  attempts: 1,
  started_at: `${day}22:35:00Z`,
  pr_opened_at: `${day}22:47:00Z`,
  ci: "passed",
  ci_rounds: 2,
  ci_actions: [
    { action: "rerun", head: "a17e3c2", checks: [{ name: "Requirements review", why: "its log names no changed file" }], at: `${day}23:07:00Z` },
    { action: "fix_round", head: "a17e3c2", round: 1, checks: [{ name: "Requirements review", why: "a review check failed again" }], at: `${day}23:09:00Z` },
    { action: "fix_round", head: "c4b92f0", round: 2, checks: [{ name: "Integration Tests", why: "failed after a rerun" }], at: `${day}23:45:00Z` },
  ],
  ci_checks: [
    { name: "Integration Tests", result: "passed" },
    { name: "Swagger specs match annotations", result: "passed" },
    { name: "Vercel", result: "failed", ignored: true },
  ],
  base_merges: [{ merge: 1, base: "9e8d7c6", files: ["docs/billing.md"], reviewed: true, at: `${day}23:30:00Z` }],
  merge_commit: "4f2c9e1",
  message: { to: "builder-DEV-12", reason: "the builder is not running; run 4 is finished" },
};

export const tracker: TrackerTicket = {
  key: "DEV-12",
  title: "fix(billing): a refunded invoice keeps its original tax line",
  url: "https://linear.app/acme/issue/DEV-12",
  status: "Done",
  after_merge: ["Repair the one invoice the bug already changed on staging."],
};

const usage = (cost: number, output: number, turns: number) => ({
  turns, input_tokens: 100, cache_write_tokens: 0, cache_read_tokens: 0, output_tokens: output, cost_usd: cost,
});

export const sessions: AgentSession[] = [
  { session: "s-b1", run_id: 4, ticket: "DEV-12", role: "builder", runtime: "claude", started_at: `${day}22:35:00Z`, ended_at: `${day}23:50:00Z`, turns: 4, usage: usage(17.5, 37863, 4) },
  { session: "s-q1", run_id: 4, ticket: "DEV-12", role: "qa", runtime: "claude", started_at: `${day}22:40:00Z`, ended_at: `${day}22:44:00Z`, turns: 2, usage: usage(3.19, 11390, 2) },
  { session: "s-r1", run_id: 4, ticket: "DEV-12", role: "reviewer", runtime: "claude", started_at: `${day}22:45:00Z`, ended_at: `${day}22:46:00Z`, turns: 1, usage: usage(4.72, 17825, 1) },
];

export const builderOutput: OutputItem[] = [
  { id: 4, kind: "text", text: "Reading the refund path.", at: `${day}22:36:00Z` },
  { id: 30, kind: "tool_use", tool: "Edit", input: { file_path: "internal/billing/refund.go", old_string: "a", new_string: "b" }, at: `${day}22:38:00Z` },
  { id: 31, kind: "tool_use", tool: "Write", input: { file_path: "internal/billing/refund_test.go", content: "package billing" }, at: `${day}22:38:30Z` },
  { id: 32, kind: "tool_use", tool: "Bash", input: { command: "go test -race ./internal/billing/" }, at: `${day}22:39:00Z` },
  { id: 33, kind: "tool_use", tool: "Edit", input: { file_path: "internal/billing/refund.go", old_string: "b", new_string: "c" }, at: `${day}23:46:00Z` },
  { id: 34, kind: "turn_end", text: "Done: the refund copies the original invoice's tax line.", at: `${day}23:50:00Z` },
];
