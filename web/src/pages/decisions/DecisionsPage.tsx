import { useEffect, useMemo, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { DecisionKind, PlanDecision, RunSummary } from "@/api/types";
import { Card } from "@/components/ui/card";
import { cn } from "@/lib/utils";
import { decisionsHref, ticketHref } from "@/routes";

// Each kind's name and badge colours, from the state pairs in
// docs/ui/README.md, so each passes 4.5:1.
const kinds: Record<DecisionKind, { label: string; badge: string }> = {
  lease: { label: "Lease", badge: "text-[#1E40AF] bg-[#DBEAFE]" },
  contract: { label: "Contract", badge: "text-[#6B21A8] bg-[#F3E8FF]" },
  change: { label: "Change request", badge: "text-[#854D0E] bg-[#FEF9C3]" },
  stall: { label: "Stalled ticket", badge: "text-[#9A3412] bg-[#FFEDD5]" },
  schema: { label: "Schema change", badge: "text-[#166534] bg-[#DCFCE7]" },
  plan: { label: "Planning", badge: "text-[#3730A3] bg-[#E0E7FF]" },
  other: { label: "Other", badge: "text-[#374151] bg-[#F3F4F6]" },
};

// kindKey is a decision's kind, or other for one this page does not know.
const kindKey = (k: string): DecisionKind => (k in kinds ? (k as DecisionKind) : "other");
const kindOf = (k: string) => kinds[kindKey(k)];

const field = "min-h-10 w-full rounded-lg border border-line bg-card px-3 text-sm text-ink";

// DecisionsPage is every architect decision in a run, newest first, with
// why it was made, filtered by kind and ticket. run is the run the address
// names; with none it is the latest.
export function DecisionsPage({ client, run }: { client: ApiClient; run?: number }) {
  const ref = run ?? "latest";
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const [decisions, setDecisions] = useState<PlanDecision[]>();
  const [error, setError] = useState<string>();
  const [kind, setKind] = useState("");
  const [ticket, setTicket] = useState("");
  useEffect(() => {
    client.runs().then(setRuns, () => setRuns([]));
    client.decisions(ref).then(setDecisions, (err: unknown) => setError(err instanceof Error ? err.message : String(err)));
  }, [client, ref]);

  const tickets = useMemo(() => [...new Set(decisions?.flatMap((d) => d.tickets))].sort(), [decisions]);
  const shown = decisions?.filter((d) => (!kind || kindKey(d.kind) === kind) && (!ticket || d.tickets.includes(ticket)));
  const picked = run ?? runs[0]?.run.id;

  return (
    <>
      <h1 className="text-2xl font-bold tracking-tight">Decisions</h1>
      <p className="m-0 text-muted">Why the architect decided what it did: each request, the decision, its reason and the tickets it affects.</p>
      <Card>
        <form aria-label="Filters" className="grid gap-4 sm:grid-cols-3" onSubmit={(e) => e.preventDefault()}>
          <Labelled id="decisions-run" label="Run">
            <select id="decisions-run" className={field} value={picked ?? ""} onChange={(e) => (window.location.hash = decisionsHref(Number(e.target.value)))}>
              {runs.map(({ run: r }) => (
                <option key={r.id} value={r.id}>
                  Run {r.id} · {r.epic}
                </option>
              ))}
            </select>
          </Labelled>
          <Labelled id="decisions-kind" label="Kind">
            <select id="decisions-kind" className={field} value={kind} onChange={(e) => setKind(e.target.value)}>
              <option value="">All kinds</option>
              {Object.entries(kinds).map(([k, v]) => (
                <option key={k} value={k}>
                  {v.label}
                </option>
              ))}
            </select>
          </Labelled>
          <Labelled id="decisions-ticket" label="Ticket">
            <select id="decisions-ticket" className={field} value={ticket} onChange={(e) => setTicket(e.target.value)}>
              <option value="">All tickets</option>
              {tickets.map((t) => (
                <option key={t} value={t}>
                  {t}
                </option>
              ))}
            </select>
          </Labelled>
        </form>
      </Card>
      {error && (
        <p role="alert" className="rounded-[14px] border border-[#FED7AA] bg-[#FFEDD5] p-4 text-[#9A3412]">
          The decisions could not be read: {error}
        </p>
      )}
      {decisions?.length === 0 && (
        <Card>
          <p className="m-0 text-muted">The architect has made no decisions in this run yet.</p>
        </Card>
      )}
      {decisions && decisions.length > 0 && shown?.length === 0 && (
        <Card>
          <p className="m-0 text-muted">No decisions match these filters.</p>
        </Card>
      )}
      {shown && shown.length > 0 && (
        <Card className="p-0">
          <ol aria-label="Decisions" className="m-0 list-none divide-y divide-line p-0">
            {shown.map((d) => (
              <Decision key={d.id} d={d} run={ref} />
            ))}
          </ol>
        </Card>
      )}
    </>
  );
}

function Decision({ d, run }: { d: PlanDecision; run: number | "latest" }) {
  const k = kindOf(d.kind);
  return (
    <li className="flex min-w-0 flex-col gap-1.5 px-4.5 py-3.5">
      <div className="flex flex-wrap items-center gap-2">
        <span className={cn("rounded-full px-2.5 py-0.5 text-xs font-semibold", k.badge)}>{k.label}</span>
        {d.at && (
          <time dateTime={d.at} className="font-mono text-xs text-muted">
            {new Date(d.at).toLocaleString()}
          </time>
        )}
      </div>
      <h2 className="m-0 text-[15px] font-semibold break-words">{d.question}</h2>
      <span>Decided: {d.answer}</span>
      <span className="text-muted break-words">Why: {d.reason || "(no reason given)"}</span>
      {d.tickets.length > 0 && (
        <span className="flex flex-wrap items-center gap-x-2 text-[13px] text-muted">
          Affects
          {d.tickets.map((t) => (
            <a key={t} href={ticketHref(t, run)} className="inline-flex min-h-10 items-center font-mono">
              {t}
            </a>
          ))}
        </span>
      )}
    </li>
  );
}

function Labelled({ id, label, children }: { id: string; label: string; children: React.ReactNode }) {
  return (
    <div className="flex flex-col gap-1.5">
      <label htmlFor={id} className="text-[13px] font-medium">
        {label}
      </label>
      {children}
    </div>
  );
}
