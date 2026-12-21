import type { ApiClient } from "@/api/client";
import type { AfmEvent, Draft, IntakeDoc, IntakeLedger, IntakeStatus, LedgerRow } from "@/api/types";

// Stage is where the page says an intake stands. The server's stages are
// indexed, reviewing, waiting, ready, drafting, uncarried, drafted and
// failed, and superseded (GET /intake/{id}/status); created is drafted with
// every live draft in the tracker, which only the drafts say.
export type Stage = "unreviewed" | "reviewing" | "questions" | "ready" | "drafting" | "drafts" | "created" | "failed" | "superseded";

// stepOf is the step a stage shows as current: review and drafting under
// way are their steps, and ready and a failure wait at theirs.
const stepOf: Partial<Record<Stage, Stage>> = { reviewing: "unreviewed", failed: "unreviewed", ready: "drafts", drafting: "drafts" };
export const currentStep = (s: Stage): Stage => stepOf[s] ?? s;

// steps are the stages in order, as the page names them; ready shares the
// drafting step, since drafting is what it waits for.
export const steps: { stage: Stage; label: string }[] = [
  { stage: "unreviewed", label: "Review" },
  { stage: "questions", label: "Questions" },
  { stage: "drafts", label: "Ledger and drafts" },
  { stage: "created", label: "Created" },
];

export const ledgerLabels: Record<string, string> = {
  carried: "Carried",
  nothing: "Nothing to build",
  deferred: "Deferred",
  uncarried: "Not carried yet",
};

export const draftLabels: Record<Draft["state"], string> = {
  draft: "Draft",
  approved: "Approved",
  dropped: "Dropped",
  created: "Created",
  held: "Held",
};

// IntakeView is one intake as the page reads it: its status, ledger and
// drafts, and the stage they put it at.
export interface IntakeView {
  status: IntakeStatus;
  ledger: IntakeLedger;
  drafts: Draft[];
  stage: Stage;
}

const inTracker = (d: Draft) => d.state === "created" || d.state === "held";

// stageOf is the page's stage for the server's status and the drafts.
export function stageOf(st: IntakeStatus, drafts: Draft[]): Stage {
  switch (st.stage) {
    case "indexed":
      return "unreviewed";
    case "reviewing":
      return "reviewing";
    case "drafting":
      return "drafting";
    case "failed":
      return "failed";
    case "waiting":
      return "questions";
    case "ready":
      return "ready";
    case "superseded":
      return "superseded";
  }
  const live = drafts.filter((d) => d.state !== "dropped");
  return live.length > 0 && live.every(inTracker) ? "created" : "drafts";
}

// createdKeys are the tracker keys of the drafts created cleanly; a held
// one waits for a person to fix its ticket first.
export const createdKeys = (drafts: Draft[]) => drafts.flatMap((d) => (d.state === "created" && d.ticket ? [d.ticket] : []));

// loadIntake reads one intake through the routes the server serves.
export async function loadIntake(client: ApiClient, id: number): Promise<IntakeView> {
  const [status, ledger, drafts] = await Promise.all([client.intakeStatus(id), client.intakeLedger(id), client.intakeDrafts(id)]);
  return { status, ledger, drafts, stage: stageOf(status, drafts) };
}

// atWork says whether an intake's agents are reviewing or drafting.
export const atWork = (s: Stage) => s === "reviewing" || s === "drafting";

// progressLine is one of an intake agent's events as the page shows it: a
// line it wrote or a tool it used; undefined for the rest.
export function progressLine(e: AfmEvent): string | undefined {
  if (!e.kind.startsWith("agent_")) return undefined;
  let body: { text?: string; tool?: string } = {};
  try {
    body = JSON.parse(e.body) as typeof body;
  } catch {
    return undefined;
  }
  if (body.tool) return `uses ${body.tool}`;
  return body.text?.trim() || undefined;
}

// clock is a time as the page shows when a stage began.
export const clock = (at?: string) => (at ? new Intl.DateTimeFormat(undefined, { hour: "numeric", minute: "2-digit" }).format(new Date(at)) : "a moment ago");

// rowCarrier is what a ledger row shows as carrying its clause, when no
// draft of the intake does.
export const rowCarrier = (r: LedgerRow) => r.reason ?? r.tickets?.join(", ") ?? r.drafts?.join(", ") ?? "";

// nameOf is a document's intake name from its file name: lower case
// letters, digits and "-", as POST /intake asks.
export function nameOf(file: string): string {
  const base = file.split(/[\\/]/).pop() ?? "";
  return base
    .replace(/\.[^.]*$/, "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "");
}

// Held is a document afm holds, by name, and the latest version it holds,
// the one a delta must be compared with.
export interface Held {
  name: string;
  latest: string;
}

// heldFor are the documents held for an epic, newest first. GET /intake
// lists newest first, and the server's latest version of a document is
// its newest, so the first of each name is its latest.
export function heldFor(docs: IntakeDoc[], epic: string): Held[] {
  const want = epic.trim().toLowerCase();
  const out: Held[] = [];
  for (const d of docs) {
    if (d.epic.toLowerCase() !== want || out.some((h) => h.name === d.name)) continue;
    out.push({ name: d.name, latest: d.version });
  }
  return out;
}

// isLatest says whether an intake is the newest version afm holds of its
// document, so a new version is compared with it.
export const isLatest = (docs: IntakeDoc[], id: number) => {
  const d = docs.find((x) => x.id === id);
  return d !== undefined && docs.find((x) => x.name === d.name)?.id === id;
};

// isMarkdown says whether a file name is Markdown, the one format the
// server reads.
export const isMarkdown = (file: string) => /\.(md|markdown)$/i.test(file);

export const message = (err: unknown) => (err instanceof Error ? err.message : String(err));
