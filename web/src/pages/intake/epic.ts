import type { Epic, EpicChange, EpicRow } from "@/api/types";
import { clock } from "./model";

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

// epicStageLabel is an epic's stage as a person reads it, with how many
// questions it waits on.
export function epicStageLabel(e: Pick<EpicRow, "stage" | "open">): string {
  return e.stage === "waiting" ? `waiting on ${plural(e.open, "question", "questions")}` : e.stage;
}

// epicSteps are the stages in order, as the stage line shows them. Tickets
// created is passed on the way to ready to build. Following the PRD is no
// step: prdBadge says it beside them.
export const epicSteps = [
  "reading",
  "reviewing",
  "waiting",
  "drafting",
  "drafts ready",
  "tickets created",
  "ready to build",
  "planning",
  "plan waiting for approval",
  "building",
  "built",
] as const;

// planPoll is how often a page reads a plan, or an epic, again while the
// plan is being made.
export const planPoll = 3000;

// elapsed says how long since at, as "4 min" or "1 h 5 min".
export function elapsed(at: string, now = Date.now()): string {
  const mins = Math.max(0, Math.floor((now - new Date(at).getTime()) / 60_000));
  if (mins < 60) return `${mins} min`;
  return `${Math.floor(mins / 60)} h ${mins % 60} min`;
}

// currentEpicStep is the step a stage shows as current; failed shows none,
// and the stage text says why.
export function currentEpicStep(stage: string): number {
  return epicSteps.findIndex((s) => s === stage);
}

// ago says how long since at, roughly, as "4 min ago".
export function ago(at: string, now = Date.now()): string {
  const mins = Math.floor((now - new Date(at).getTime()) / 60_000);
  if (mins < 1) return "just now";
  if (mins < 60) return `${mins} min ago`;
  const hours = Math.floor(mins / 60);
  return hours < 24 ? `${hours} h ago` : `${Math.floor(hours / 24)} d ago`;
}

type Watch = Pick<Epic, "latest" | "read_at" | "stopped_at" | "stop_reason">;

// prdBadge says whether afm follows the epic's PRD: from its start until
// it is built, with the version taken in and when the PRD was last read;
// once following stops, why.
export function prdBadge(e: Watch): string {
  if (e.stopped_at) return `PRD no longer watched${e.stop_reason ? `: ${e.stop_reason}` : ""}`;
  const parts = ["PRD watched"];
  if (e.latest) parts.push(`v${e.latest}`);
  if (e.read_at) parts.push(`read ${ago(e.read_at)}`);
  return parts.join(", ");
}

// buildLabel is the button that plans an epic's tickets to build: Start
// building for its first run, Plan again after its plan failed, Build N
// new tickets for those added later, Build N tickets again once a stopped
// run that cannot be continued frees its tickets.
export function buildLabel(e: Pick<Epic, "build_run" | "to_build" | "stage" | "offered_again">): string {
  if (e.stage === "plan failed") return "Plan again";
  if (e.offered_again) return `Build ${plural(e.to_build.length, "ticket", "tickets")} again`;
  return e.build_run ? `Build ${plural(e.to_build.length, "new ticket", "new tickets")}` : "Start building";
}

// changeTitle says what approving a change does to its ticket.
export function changeTitle(c: EpicChange): string {
  switch (c.action) {
    case "edit":
      return `Edit ${c.ticket ?? ""}`;
    case "new ticket":
      return c.ticket ? `New ticket for ${c.ticket}` : `New ticket for ${c.new_clause ?? "a new clause"}`;
    case "remove":
      return `Remove from ${c.ticket ?? ""}`;
  }
  return `Change ${c.id}`;
}

export const pluralOf = plural;

// upperFirst is s as a sentence starts it: the server's reasons start lower
// case, to read inside its own lines.
export const upperFirst = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);

// needsMe counts what on an epic's page waits for the person: open
// questions, drafts and changes to approve, and pull requests ready to
// merge.
export function needsMe(e: Pick<EpicRow, "open" | "waiting">, readyToMerge: number): number {
  return e.open + e.waiting + readyToMerge;
}

// countsPoll is how often a page reads an epic again while the server is
// still reading its tickets' statuses from the tracker.
export const countsPoll = 1000;

type Counts = Pick<EpicRow, "counts_at" | "counts_refreshing" | "counts_error">;

// countsNote says how far to trust an epic's built count: still being read
// with nothing known yet, or as of when it was last read and why it is not
// newer. Counts read fine and current need no note.
export function countsNote(e: Counts): string | undefined {
  const asOf = e.counts_at && `as of ${clock(e.counts_at)}`;
  if (e.counts_error) return asOf ? `${asOf}, the tracker could not be read` : "the tracker could not be read";
  if (e.counts_refreshing) return asOf ? `${asOf}, refreshing` : "reading the tracker";
  return undefined;
}
