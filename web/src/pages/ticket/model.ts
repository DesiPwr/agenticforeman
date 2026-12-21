import type { AfmEvent, AgentSession, OutputItem, Run, Ticket } from "@/api/types";

// The ticket page's figures, worked out from what afm's API recorded. Each
// function is pure, so the tests can feed it a recorded run.

type Body = Record<string, unknown>;

function body(e: AfmEvent): Body {
  try {
    const v: unknown = JSON.parse(e.body);
    return v && typeof v === "object" ? (v as Body) : {};
  } catch {
    // Some events, such as a merge, carry a sentence rather than JSON.
    return {};
  }
}

const str = (v: unknown) => (typeof v === "string" ? v : "");
const num = (v: unknown) => (typeof v === "number" ? v : 0);
const strs = (v: unknown) => (Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : []);

// ticketEvents are a run's events about one ticket: those it is the
// subject of, and those whose body names it, such as its plan leases and
// its builder's output.
export function ticketEvents(evs: AfmEvent[], key: string): AfmEvent[] {
  return evs.filter((e) => e.subject === key || body(e).ticket === key);
}

export type Tone = "plan" | "build" | "ok" | "warn" | "retry";

export interface Step {
  at: string;
  title: string;
  detail: string;
  tone: Tone;
}

interface Finding {
  severity: string;
  file?: string;
  line?: number;
  summary: string;
}

function foundIn(e: AfmEvent): { started: string; round: number; findings: Finding[] } {
  const b = body(e);
  const fs = Array.isArray(b.findings) ? (b.findings as Finding[]) : [];
  return { started: str(b.started), round: num(b.round), findings: fs };
}

const gateKinds = new Set(["qa_findings", "review_findings"]);

// gateRuns numbers each run of the review gate from 1, in the order they
// started. The gate runs again after every CI fix round and counts its
// rounds from 0 each time, so rounds compare only within one run.
function gateRuns(events: AfmEvent[]): Map<string, number> {
  const runs = new Map<string, number>();
  for (const e of events) {
    if (!gateKinds.has(e.kind)) continue;
    const s = foundIn(e).started;
    if (!runs.has(s)) runs.set(s, runs.size + 1);
  }
  return runs;
}

const mustFix = (fs: Finding[]) => fs.filter((f) => f.severity === "must-fix");

// gateStep is a QA or review round: passed, or what goes back to the builder.
// The pack's review gate's marker is shown when its skill ran the review. A
// gate review that could not run what it needed is incomplete, never passed.
// What it left out under the pack's gate_may_skip is shown either way.
function gateStep(e: AfmEvent, who: string): Omit<Step, "at"> {
  const { round, findings } = foundIn(e);
  const marker = str(body(e).marker);
  const skipped = str(body(e).skipped);
  const said = (skipped ? ` Not run, as the pack allows: ${skipped}.` : "") + (marker ? ` The review gate said ${marker}.` : "");
  const open = mustFix(findings);
  const incomplete = str(body(e).incomplete);
  if (incomplete) {
    const next = open.length > 0 ? `${open.map((f) => f.summary).join("; ")}: back to the builder.` : "Held for the operator.";
    return { title: `${who} incomplete`, detail: `Round ${round}: the review gate could not run: ${incomplete}. ${next}${said}`, tone: "warn" };
  }
  if (open.length > 0) {
    return { title: `${who} found ${open.length} to fix`, detail: `Round ${round}: ${open.map((f) => f.summary).join("; ")}. Back to the builder.${said}`, tone: "warn" };
  }
  const kept = findings.length ? `; ${findings.length} left for the pull request` : "";
  return { title: `${who} passed`, detail: `Round ${round}: nothing must be fixed${kept}.${said}`, tone: "ok" };
}

// whyOf is why afm gave each check what it did, as one phrase.
function whyOf(b: Body): string {
  const why = (b.why ?? {}) as Record<string, string>;
  return strs(b.checks)
    .map((c) => why[c])
    .filter(Boolean)
    .join("; ");
}

const checksOf = (b: Body) => strs(b.checks).join(", ") || "a check";

// describe is what one event adds to the timeline, or null for events the
// timeline leaves out, such as each line of an agent's output.
function describe(e: AfmEvent, builderStarted: boolean): Omit<Step, "at"> | null {
  const b = body(e);
  const args = (b.args ?? {}) as Body;
  switch (e.kind) {
    case "lease_granted":
      return { title: `Lease on ${e.subject}`, detail: b.by === "plan" ? "Granted by the plan." : `Granted by ${str(b.by) || "its owner"}.`, tone: "plan" };
    case "agent_session":
      if (builderStarted || !e.subject.startsWith("builder-")) return null;
      return { title: "Build started", detail: `${e.subject} started work in its own worktree.`, tone: "build" };
    case "contract_change_requested":
      return { title: "Contract change asked", detail: `${str(b.surface)}: ${str(b.change)}, because ${str(b.reason)}.`, tone: "plan" };
    case "contract_change_accepted":
      return { title: "Contract change accepted", detail: `${str(b.surface)} moves to version ${num(b.to_version)}: ${str(b.reason)}.`, tone: "ok" };
    case "contract_change_refused":
      return { title: "Contract change refused", detail: `${str(b.surface)}: ${str(b.reason)}.`, tone: "warn" };
    case "contract_paused":
      return { title: "Paused for a contract change", detail: `${str(b.surface)} is moving to version ${num(b.to_version)}.`, tone: "retry" };
    case "builder_question":
      return { title: "Asked the architect", detail: str(b.question), tone: "build" };
    case "question_answered":
      return { title: "The architect answered", detail: str(b.answer), tone: "ok" };
    case "question_passed":
      return { title: "Passed to a person", detail: str(b.answer) || `passed to the person as decision ${num(b.decision_id)}`, tone: "retry" };
    case "question_raised":
      return { title: "Raised to a person", detail: `The question ${str(b.answer)}, so afm raised it to the person.`, tone: "warn" };
    case "operator_answered":
      // The operator answered the builder's question to them.
      return {
        title: `Question ${num(b.question_id)} answered`,
        detail: `${str(b.agent)} asked: ${str(b.question)} Answered in message ${num(b.message_id)}: ${str(b.answer)}`,
        tone: "ok",
      };
    case "report":
      return { title: `Builder reported ${str(args.status) || "in"}`, detail: str(args.summary), tone: args.status === "blocked" ? "warn" : "build" };
    case "qa_findings":
      return gateStep(e, "QA");
    case "review_findings":
      return gateStep(e, "Review");
    case "ci_pending":
      // Only a head with no check yet: a running check is no news.
      if (b.no_checks !== true) return null;
      return { title: "Waiting for CI", detail: `waiting for CI: no checks reported yet${b.head ? ` on ${str(b.head)}` : ""}.`, tone: "retry" };
    case "ci_none":
      if (b.allowed === true) {
        return { title: "No CI", detail: `${str(b.reason)}. CI counts as passed: the pack or project allows a repo without CI.`, tone: "ok" };
      }
      return { title: "No CI", detail: `${str(b.reason)}. Held: the pack or project does not allow a repo without CI.`, tone: "warn" };
    case "ci_failed":
      return { title: "CI failed", detail: `${checksOf(b)} failed${b.head ? ` on ${str(b.head)}` : ""}.`, tone: "warn" };
    case "ci_rerun":
      return { title: "Rerun", detail: `${checksOf(b)}${b.head ? ` on ${str(b.head)}` : ""} rerun once: ${whyOf(b) || "it may be flaky"}.`, tone: "retry" };
    case "ci_retitle":
      return { title: "Retitled", detail: `${checksOf(b)} refused the pull request's title, so afm retitled it "${str(b.title)}" and ran the check again.`, tone: "retry" };
    case "ci_fix_round":
      return { title: `Fix round ${num(b.round)}`, detail: `The builder fixes ${checksOf(b)} on ${str(b.head)}: ${whyOf(b) || "it failed"}.`, tone: "build" };
    case "ci_passed":
      return { title: "CI passed", detail: "Every required check passed.", tone: "ok" };
    case "ci_stalled":
      return { title: "CI stalled", detail: `${checksOf(b)} still failed after the fix rounds.`, tone: "warn" };
    case "pr_approved":
      return { title: "Approved", detail: e.body, tone: "ok" };
    case "pr_changes_requested":
      return { title: "Changes requested", detail: e.body, tone: "warn" };
    case "base_merged":
      return { title: "Base merged", detail: baseMerged(b), tone: "build" };
    case "stalled":
      return { title: "Stalled", detail: str(b.reason), tone: "warn" };
    case "stall_retry":
      return { title: "A new builder starts", detail: str(b.decision), tone: "retry" };
    case "stall_held":
      return { title: "Held for a person", detail: str(b.reason) || str(b.decision), tone: "warn" };
    case "resume_asked":
      return { title: `Resumed by ${str(b.by) || "a person"}`, detail: resumeAsked(b), tone: "retry" };
    case "resumed":
      return resumed(b);
    case "capacity_waiting":
      return { title: "Waiting for capacity", detail: str(b.reason), tone: "retry" };
    case "merge_waiting":
      return { title: "Waiting for a merge", detail: str(b.wait), tone: "retry" };
    case "operator_merged":
    case "pr_merged":
      return { title: "Merged", detail: e.body, tone: "ok" };
    case "merge_noticed":
      return {
        title: "Merged outside afm",
        detail: `Pull request #${num(b.pr)} merged${b.by ? ` by ${str(b.by)}` : ""}${b.commit ? ` as ${str(b.commit)}` : ""} while the ticket was ${str(b.was)}; afm marked it done.`,
        tone: "ok",
      };
    case "pr_closed":
      return { title: "Pull request closed", detail: e.body, tone: "warn" };
    case "check_started":
      return { title: `Running ${str(b.name)}`, detail: checkRunning, tone: "build" };
    case "check_finished": {
      const last = lastLine(str(b.output));
      return {
        title: `${str(b.name)} ${b.passed ? "passed" : "failed"}`,
        detail: `After ${duration(num(b.took) / 60e9)}${last ? `: ${last}` : "."}`,
        tone: b.passed ? "ok" : "warn",
      };
    }
    case "check_reused": {
      // Where the reused result ran, so a reuse across a recreated stack shows.
      const stack = str(b.stack) ? ` in stack ${str(b.stack)}` : "";
      const head = str(b.head).slice(0, 7) || "the same commit";
      return {
        title: `Reused ${str(b.name) || "a check"}`,
        detail: `Passed when the ${str(b.ran) || "afm"} ran it on ${head}${stack}; not run again.`,
        tone: "ok",
      };
    }
    case "check_unfinished":
      return {
        title: "afm runs the checks",
        detail: `The builder reported blocked only because a check did not finish in its session: ${str(b.summary)}`,
        tone: "retry",
      };
  }
  return null;
}

const checkRunning = "For the builder, outside its session.";

const lastLine = (s: string) => s.trim().split("\n").pop()?.trim() ?? "";

// resumeAsked is a person's resume of a held ticket: their note and why
// afm held it.
function resumeAsked(b: Body): string {
  const note = str(b.note) ? `Note for the builder: ${str(b.note)}.` : "No note.";
  const held = str(b.reason) ? ` Held because ${str(b.reason)}.` : "";
  const waits = str(b.waits) ? ` Resumed while ${str(b.waits)}.` : "";
  return note + held + waits;
}

// resumed is a run taking a resume: the held builder's session going on,
// or a new builder from the kept work.
function resumed(b: Body): Omit<Step, "at"> {
  const by = str(b.by) || "a person";
  if (str(b.session)) {
    const note = str(b.note) ? `with ${by}'s note: ${str(b.note)}.` : `on ${by}'s resume, with no note.`;
    return { title: "Builder resumed", detail: `Its session goes on ${note}`, tone: "retry" };
  }
  const note = str(b.note) ? ` Note: ${str(b.note)}.` : " No note.";
  return { title: "A new builder starts", detail: `From the kept work of run ${num(b.from_run)}, with ${by}'s resume.${note}`, tone: "retry" };
}

function baseMerged(b: Body): string {
  const conflicts = strs(b.conflicts);
  const files = strs(b.files);
  const what = conflicts.length ? `, with conflicts in ${conflicts.join(", ")}` : files.length ? `, changing ${files.join(", ")}` : "";
  return `Merge ${num(b.merge)} brought in ${str(b.base)}${what}${b.reviewed ? "; reviewed" : ""}.`;
}

const minutes = (from?: string, to?: string) => (from && to ? (Date.parse(to) - Date.parse(from)) / 60000 : NaN);

export function duration(mins: number): string {
  if (!Number.isFinite(mins) || mins < 0) return "Not yet";
  const m = Math.round(mins);
  return m < 60 ? `${m} min` : `${Math.floor(m / 60)}h ${m % 60}m`;
}

// timeline is every step of the ticket, oldest first: the run starting,
// its leases, build, contracts, QA, review, pull request, each CI rerun
// and fix round, base merges and the merge.
export function timeline({ run, ticket, events }: { run?: Run; ticket: Ticket; events: AfmEvent[] }): Step[] {
  const steps: Step[] = [];
  if (run?.started_at) steps.push({ at: run.started_at, title: `Run ${run.id} started`, detail: `${run.epic} from its approved plan.`, tone: "plan" });
  let built = false;
  // A check afm runs for the builder shows as one step whose detail follows
  // its latest output, rather than a step for every output event.
  const checks = new Map<number, Step>();
  for (const e of events) {
    if (e.kind === "check_output") {
      const step = checks.get(num(body(e).request));
      const last = lastLine(str(body(e).output));
      if (step && last) step.detail = `${checkRunning} Latest output: ${last}`;
      continue;
    }
    const d = describe(e, built);
    if (!d) continue;
    if (e.kind === "agent_session") built = true;
    const step = { at: e.at, ...d };
    if (e.kind === "check_started") checks.set(num(body(e).request), step);
    steps.push(step);
  }
  if (ticket.pr && ticket.pr_opened_at) {
    steps.push({ at: ticket.pr_opened_at, title: `Pull request #${ticket.pr} opened`, detail: prDetail(ticket), tone: "build" });
  }
  // A stable sort keeps events of the same second in the order recorded.
  steps.sort((a, b) => Date.parse(a.at) - Date.parse(b.at));
  // While the pull request still waits with no check, its last waiting
  // step says for how long, as afm reports it.
  const waiting = steps.findLast((s) => s.title === "Waiting for CI");
  if (waiting && ticket.ci_waiting) waiting.detail = ticket.ci_waiting;
  return steps;
}

function prDetail(t: Ticket): string {
  const m = minutes(t.started_at, t.pr_opened_at);
  return Number.isFinite(m) ? `${duration(m)} after the build started.` : "Opened by the builder's branch.";
}

export interface CIRound {
  round: string;
  head: string;
  checks: string;
  action: string;
  at?: string;
}

// ciRounds is each rerun and fix round afm gave the pull request, under
// the fix round it came in, then the head that passed.
export function ciRounds(ticket: Ticket, events: AfmEvent[]): CIRound[] {
  let round = 0;
  const rows: CIRound[] = (ticket.ci_actions ?? []).map((a) => {
    if (a.action === "fix_round") round = a.round ?? round + 1;
    const why = a.checks.map((c) => c.why).filter(Boolean).join("; ");
    const did = a.action === "rerun" ? "Rerun once" : "Fix round";
    return { round: String(round), head: a.head, checks: a.checks.map((c) => c.name).join(", "), action: why ? `${did}: ${why}` : did, at: a.at };
  });
  const passed = events.findLast((e) => e.kind === "ci_passed");
  if (passed && rows.length) rows.push({ round: "Done", head: str(body(passed).head) || "Latest", checks: "None", action: "Every check passed", at: passed.at });
  const stalled = events.findLast((e) => e.kind === "ci_stalled");
  if (stalled) rows.push({ round: "Stalled", head: str(body(stalled).head), checks: checksOf(body(stalled)), action: "Still failing after the fix rounds; held for a person", at: stalled.at });
  return rows;
}

export interface CICheckRow {
  name: string;
  result: string;
  counted: string;
}

// ciChecks are the checks afm's last CI verdict was made from, so the page
// shows why CI passed or failed. An ignored check did not count.
export function ciChecks(ticket: Ticket): CICheckRow[] {
  return (ticket.ci_checks ?? []).map((c) => ({
    name: c.name,
    result: c.result.charAt(0).toUpperCase() + c.result.slice(1),
    counted: c.ignored ? "Ignored by the pack or project" : "Counted",
  }));
}

export interface FindingRow {
  source: string;
  severity: "Blocking" | "Should fix";
  where: string;
  text: string;
  status: string;
}

// findings are what QA, the reviewer and CI found, blocking first. A
// blocking QA or review finding is fixed once a later round of the same
// gate run no longer finds it; a failed CI check once CI passes, or a
// later head fails without it.
export function findings(events: AfmEvent[]): FindingRow[] {
  const rows: FindingRow[] = [];
  const runs = gateRuns(events);
  const gates: [string, string][] = [
    ["qa_findings", "QA"],
    ["review_findings", "Review"],
  ];
  for (const [kind, who] of gates) {
    const rounds = events.filter((e) => e.kind === kind).map(foundIn);
    for (const r of rounds) {
      const run = runs.size > 1 ? `gate run ${runs.get(r.started)}, ` : "";
      for (const f of r.findings) {
        const blocking = f.severity === "must-fix";
        const cleared = rounds.find((l) => l.started === r.started && l.round > r.round && !l.findings.some((x) => x.summary === f.summary));
        rows.push({
          source: `${who}, ${run}round ${r.round}`,
          severity: blocking ? "Blocking" : "Should fix",
          where: f.line ? `${f.file}:${f.line}` : (f.file ?? ""),
          text: f.summary,
          status: !blocking ? "Not blocking" : cleared ? `Fixed in round ${cleared.round}` : "Open",
        });
      }
    }
  }
  events.forEach((e, i) => {
    if (e.kind !== "ci_fix_round") return;
    const b = body(e);
    const why = (b.why ?? {}) as Record<string, string>;
    const later = events.slice(i + 1);
    for (const check of strs(b.checks)) {
      const fixed = later.some(
        (l) => l.kind === "ci_passed" || (l.kind === "ci_failed" && str(body(l).head) !== str(b.head) && !strs(body(l).checks).includes(check)),
      );
      rows.push({
        source: `CI, fix round ${num(b.round)}`,
        severity: "Blocking",
        where: str(b.head),
        text: why[check] ? `${check} failed: ${why[check]}` : `${check} failed`,
        status: fixed ? "Fixed" : "Open",
      });
    }
  });
  return rows.sort((a, b) => (a.severity === b.severity ? 0 : a.severity === "Blocking" ? -1 : 1));
}

// costByRole is the ticket's cost at API prices, by role, highest first.
export function costByRole(sessions: AgentSession[]): { total: number; roles: { role: string; cost: number }[] } {
  const by = new Map<string, number>();
  for (const s of sessions) by.set(s.role, (by.get(s.role) ?? 0) + s.usage.cost_usd);
  const roles = [...by].map(([role, cost]) => ({ role, cost: round2(cost) })).sort((a, b) => b.cost - a.cost);
  return { total: round2(roles.reduce((t, r) => t + r.cost, 0)), roles };
}

const round2 = (n: number) => Math.round(n * 100) / 100;

const editTools = new Set(["Edit", "MultiEdit", "Write", "NotebookEdit"]);

// filesChanged are the files a session's edits touched, once each, in the
// order first edited.
export function filesChanged(items: OutputItem[]): string[] {
  const seen = new Set<string>();
  for (const it of items) {
    if (it.kind !== "tool_use" || !it.tool || !editTools.has(it.tool)) continue;
    const input = (it.input ?? {}) as Body;
    const path = str(input.file_path) || str(input.notebook_path);
    if (path) seen.add(path);
  }
  return [...seen];
}

export function bytes(n: number): string {
  if (n >= 2 ** 30) return `${(n / 2 ** 30).toFixed(1)} GB`;
  return `${Math.round(n / 2 ** 20)} MB`;
}

const mergeKinds = new Set(["operator_merged", "pr_merged"]);

export interface Fact {
  label: string;
  value: string;
}

// facts are the side panel's figures. peakMemory and files are left out
// when nothing recorded them.
export function facts(o: { run?: Run; ticket: Ticket; events: AfmEvent[]; peakMemory?: number; files?: number }): Fact[] {
  const { run, ticket, events } = o;
  const merged = events.findLast((e) => mergeKinds.has(e.kind));
  // Each gate run's last round is how many fix rounds that run gave.
  const last = new Map<string, number>();
  for (const e of events) {
    if (!gateKinds.has(e.kind)) continue;
    const { started, round } = foundIn(e);
    last.set(started, Math.max(last.get(started) ?? 0, round));
  }
  const reviewRounds = [...last.values()].reduce((t, n) => t + n, 0);
  const reruns = (ticket.ci_actions ?? []).filter((a) => a.action === "rerun").length;
  // A pinned ticket builds on that machine alone.
  const pin: Fact[] = ticket.pin ? [{ label: "Pinned to", value: ticket.pinned_by ? `${ticket.pin}, by ${ticket.pinned_by}` : ticket.pin }] : [];
  return [
    { label: "Time to PR", value: duration(minutes(ticket.started_at, ticket.pr_opened_at)) },
    { label: "Plan to merge", value: duration(minutes(run?.started_at, merged?.at)) },
    { label: "CI fix rounds", value: String(ticket.ci_rounds ?? 0) },
    { label: "Review fix rounds", value: String(reviewRounds) },
    { label: "Reruns", value: String(reruns) },
    { label: "Peak memory", value: o.peakMemory ? bytes(o.peakMemory) : "Not recorded" },
    { label: "Files changed", value: o.files ? String(o.files) : "Not recorded" },
    ...pin,
  ];
}
