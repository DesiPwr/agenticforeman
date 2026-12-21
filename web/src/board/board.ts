import type { AfmEvent, Report, RunSummary, TicketLine } from "@/api/types";

// Go writes a duration in nanoseconds.
const nsPerMs = 1_000_000;

export interface Totals {
  tickets: number;
  merged: number;
  queued: number;
  pullRequests: number;
  medianToPR: number | null; // ms
  ciRounds: number;
  cost: number;
  architectCost: number;
  planToLastMerge: number | null; // ms
}

// runTotals is the board's row of totals, worked out from the run's report.
export function runTotals(r: Report): Totals {
  const toPR = r.lines.filter((l) => l.pr && l.time_to_pr > 0).map((l) => l.time_to_pr / nsPerMs);
  const approved = r.plan_approved_at ? Date.parse(r.plan_approved_at) : NaN;
  const merged = r.last_merged_at ? Date.parse(r.last_merged_at) : NaN;
  return {
    tickets: r.lines.length,
    merged: r.lines.filter((l) => l.state === "done").length,
    queued: r.lines.filter((l) => l.state === "queued").length,
    pullRequests: toPR.length,
    medianToPR: median(toPR),
    ciRounds: r.lines.reduce((n, l) => n + l.ci_rounds, 0),
    cost: r.total_usage.cost_usd,
    architectCost: r.usage.filter((u) => u.role === "architect").reduce((n, u) => n + u.cost_usd, 0),
    planToLastMerge: Number.isNaN(approved) || Number.isNaN(merged) ? null : Math.max(merged - approved, 0),
  };
}

function median(xs: number[]): number | null {
  if (xs.length === 0) return null;
  const s = [...xs].sort((a, b) => a - b);
  const mid = Math.floor(s.length / 2);
  const hi = s[mid] ?? 0;
  return s.length % 2 ? hi : ((s[mid - 1] ?? hi) + hi) / 2;
}

// The table's filters, and the states each one shows.
export const filters = ["All", "Queued", "Building", "Review", "Merged", "Stalled"] as const;
export type Filter = (typeof filters)[number];

const filterStates: Record<Exclude<Filter, "All">, string[]> = {
  Queued: ["queued"],
  Building: ["building"],
  Review: ["review"],
  Merged: ["done"],
  Stalled: ["stalled", "held", "interrupted", "closed"],
};

export function filterLines(lines: TicketLine[], f: Filter): TicketLine[] {
  if (f === "All") return lines;
  return lines.filter((l) => filterStates[f].includes(l.state));
}

// The table's groups, in the order it shows them: tickets a person may want
// to look at, then those yet to start, then those that have ended. A state
// not named here goes with the queued ones.
const activeStates = ["building", "review", "held", "stalled", "interrupted"];
const endedStates = ["done", "closed", "moved"];

function groupOf(state: string): number {
  if (activeStates.includes(state)) return 0;
  if (endedStates.includes(state)) return 2;
  return 1;
}

// orderLines lists active tickets first, then queued, then merged and done,
// each group in key order with numbers compared as numbers (XY-9 before
// XY-10), so a long run's live tickets are at the top.
export function orderLines(lines: TicketLine[]): TicketLine[] {
  return [...lines].sort(
    (a, b) => groupOf(a.state) - groupOf(b.state) || a.ticket.localeCompare(b.ticket, undefined, { numeric: true }),
  );
}

// A state's name and badge colours from docs/ui/README.md. Each pair passes
// 4.5:1.
const states: Record<string, { label: string; badge: string }> = {
  done: { label: "Merged", badge: "text-[#166534] bg-[#DCFCE7]" },
  building: { label: "Building", badge: "text-[#1E40AF] bg-[#DBEAFE]" },
  queued: { label: "Queued", badge: "text-[#374151] bg-[#F3F4F6]" },
  review: { label: "Review", badge: "text-[#6B21A8] bg-[#F3E8FF]" },
  stalled: { label: "Stalled", badge: "text-[#9A3412] bg-[#FFEDD5]" },
  held: { label: "Held", badge: "text-[#854D0E] bg-[#FEF9C3]" },
  interrupted: { label: "Interrupted", badge: "text-[#9A3412] bg-[#FFEDD5]" },
  closed: { label: "Closed", badge: "text-[#374151] bg-[#F3F4F6]" },
  moved: { label: "Moved", badge: "text-[#374151] bg-[#F3F4F6]" },
  running: { label: "Running", badge: "text-[#1E40AF] bg-[#DBEAFE]" },
  finished: { label: "Finished", badge: "text-[#166534] bg-[#DCFCE7]" },
  planned: { label: "Planned", badge: "text-[#854D0E] bg-[#FEF9C3]" },
  stopped: { label: "Stopped", badge: "text-[#374151] bg-[#F3F4F6]" },
};

export function stateOf(s: string): { label: string; badge: string } {
  return states[s] ?? { label: sentence(s.replace(/_/g, " ")), badge: "text-[#374151] bg-[#F3F4F6]" };
}

function sentence(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1);
}

// duration is minutes, or hours and minutes, as the mockup writes them.
export function duration(ms: number): string {
  const m = Math.round(ms / 60_000);
  if (m < 60) return `${m} min`;
  return `${Math.floor(m / 60)}h ${m % 60}m`;
}

export function money(usd: number): string {
  return `$${usd.toFixed(2)}`;
}

export function memory(bytes: number): string {
  if (bytes <= 0) return "-";
  const gb = bytes / 2 ** 30;
  return gb >= 1 ? `${gb.toFixed(1)} GB` : `${Math.round(bytes / 2 ** 20)} MB`;
}

// runSummary is a run card's one line.
export function runSummary(s: RunSummary): string {
  if (s.run.state === "planned") return "Planned, not started";
  if (s.tickets === 0) return "No tickets yet";
  return `${s.merged} of ${s.tickets} merged`;
}

// runName is a run's epic, then its first three tickets, so runs of one
// epic tell apart.
export function runName(s: RunSummary): string {
  const keys = s.keys ?? [];
  let tickets = keys.slice(0, 3).join(", ");
  if (keys.length > 3) tickets += ` +${keys.length - 3} more`;
  return [s.run.epic, tickets].filter(Boolean).join(" · ");
}

// hiddenByDefault is a run that planned no tickets, or stopped with none
// merged: nothing in it to come back to.
export function hiddenByDefault(s: RunSummary): boolean {
  return s.tickets === 0 || (s.run.state === "stopped" && s.merged === 0);
}

export type Tone = "good" | "warn" | "info";

export interface Activity {
  who: string;
  text: string;
  tone: Tone;
}

// Kinds the activity panel leaves out: each agent's turn-by-turn output and
// the samplers' readings would drown what a person wants to see.
const quiet = new Set(["resources_sampled", "usage_probed", "tool_call", "delivered", "session", "text", "turn_end", "tool_use"]);

// describeEvent puts an event in words a person reads, or null for one the
// panel leaves out.
export function describeEvent(e: AfmEvent): Activity | null {
  if (quiet.has(e.kind) || e.kind.startsWith("agent_")) return null;
  const who = e.subject === "run" ? "Run" : e.subject;
  const body = fields(e.body);
  const say = (text: string, tone: Tone = "info") => ({ who, text, tone });
  switch (e.kind) {
    case "ticket_state":
      return say(`is now ${stateOf(e.body).label}`, e.body === "done" ? "good" : e.body === "stalled" ? "warn" : "info");
    case "pr_opened":
      return say(`opened pull request ${e.body}`);
    case "pr_merged":
    case "operator_merged":
      return say("merged", "good");
    case "pr_approved":
      return say("pull request approved", "good");
    case "pr_changes_requested":
      return say("changes requested on the pull request", "warn");
    case "pr_closed":
      return say("pull request closed without merging", "warn");
    case "ci_passed":
      return say("CI passed", "good");
    case "ci_failed":
      return say("CI failed", "warn");
    case "ci_pending":
      return say("CI is running");
    case "ci_rerun":
      return say("CI rerun, judged flaky");
    case "ci_retitle":
      return say("pull request retitled to its shape, check rerun");
    case "ci_fix_round":
      return say(`CI failed, fix round ${String(body.round ?? "")}`.trim(), "warn");
    case "ci_stalled":
      return say("CI stalled", "warn");
    case "stalled":
      return say(body.reason ? `stalled: ${String(body.reason)}` : "stalled", "warn");
    case "stall_retry":
      return say("given a new builder after stalling");
    case "stall_held":
      return say("held for a person", "warn");
    case "stall_split":
      return say("split into smaller tickets");
    case "capacity_waiting":
      return say("waits for machine capacity", "warn");
    case "capacity_cleared":
      return say("cleared the capacity checks");
    case "merge_waiting":
      return say("waits for another ticket to merge");
    case "base_merged":
      return say("merged the base branch in");
    case "ask_human":
      return say("asked you a question", "warn");
    case "run_ended":
      return say(e.body || "ended", e.body === "finished" ? "good" : "warn");
    case "checks_changed":
      return say(checksChanged(body), "warn");
  }
  return say(e.kind.replace(/_/g, " "));
}

// checksChanged names the checks a continued run dropped and took up, as
// its pack or project changed them since it last ran.
function checksChanged(body: Record<string, unknown>): string {
  const list = (v: unknown) => (Array.isArray(v) ? v.map(String).join(", ") : "");
  const parts = [];
  const removed = list(body.removed);
  const added = list(body.added);
  if (removed) parts.push(`removed ${removed}`);
  if (added) parts.push(`added ${added}`);
  return parts.length ? `checks changed: ${parts.join("; ")}` : "checks changed";
}

// fields reads an event body that is JSON, or nothing for one that is not.
function fields(body: string): Record<string, unknown> {
  if (!body.startsWith("{")) return {};
  try {
    return JSON.parse(body) as Record<string, unknown>;
  } catch {
    return {};
  }
}
