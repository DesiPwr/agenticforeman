import type { PersonDecision, Run } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { cn } from "@/lib/utils";
import { decisionsHref, logsHref, planHref, reportHref, resourcesHref } from "@/routes";
import { stateOf } from "./board";

const linkClass =
  "inline-flex min-h-10 items-center rounded-lg border border-line bg-card px-3.5 font-semibold text-ink no-underline hover:bg-accent-soft";

interface Props {
  run: Run;
  // server holds the run: "" this one.
  server: string;
  waiting?: string; // says the run is kept going for a person's decision
  onStop: () => void;
  stopping: boolean;
  onContinue: () => void;
  continuing: boolean;
}

// RunHeader is the run menu on Work: the run, the
// repos it builds in and who started it, and links to its plan, decisions,
// resources, morning report and logs. Stop run shows only while it runs,
// and Continue only once it stopped or finished with tickets not done, to
// carry on where it was. An ended run says why it ended.
export function RunHeader({ run, server, waiting, onStop, stopping, onContinue, continuing }: Props) {
  const state = stateOf(run.state);
  const on = server || undefined;
  // An older server does not say continuable, so a stopped run still is.
  // One an older afm started without keeping its options says it cannot be.
  const canContinue = !run.cannot_continue && (run.state === "stopped" || run.continuable === true);
  const facts = [
    server,
    run.repos && run.repos.length > 1 ? run.repos.join(", ") : run.repo,
    run.base && `base ${run.base}`,
    run.started_by && `started by ${run.started_by}${run.started_at ? ` ${when(run.started_at)}` : ""}`,
    run.version && `afm ${run.version}`,
  ].filter(Boolean);
  return (
    <Card aria-label={`Run ${run.id}${server ? ` on ${server}` : ""}`} role="region" className="flex flex-wrap items-center justify-between gap-4 px-6">
      <div className="flex min-w-0 flex-col gap-1.5 wrap-anywhere">
        <div className="flex flex-wrap items-center gap-2.5">
          <h2 className="m-0 min-w-0 text-lg font-bold tracking-tight">
            Run {run.id} · {run.epic}
          </h2>
          <span className={cn("rounded-full px-2.5 py-0.5 text-xs font-semibold", state.badge)}>{state.label}</span>
          {waiting && run.state === "running" && (
            <a href="#/needs" className="rounded-full bg-[#FFEDD5] px-2.5 py-0.5 text-xs font-semibold text-[#9A3412] no-underline">
              {waiting}
            </a>
          )}
        </div>
        <div className="text-[13px] text-muted">{facts.join(" · ")}</div>
        {run.ended && <div className="text-[13px] text-ink">Ended: {run.ended}</div>}
        {run.cannot_continue && (
          <div className="text-[13px] text-muted">
            It cannot be continued: {run.cannot_continue}. Its tickets not done are offered to build again from its epic.
          </div>
        )}
        {canContinue && (
          <div className="text-[13px] text-muted">
            Continue it here, or with <code>afm run --continue {run.id}</code>
          </div>
        )}
        {run.decisions && run.decisions.length > 0 && <Pending decisions={run.decisions} />}
      </div>
      <nav aria-label={`Run ${run.id} menu`} className="flex flex-wrap gap-2">
        <a href={planHref(run.id, on)} className={linkClass}>
          Plan
        </a>
        <a href={decisionsHref(run.id, on)} className={linkClass}>
          Decisions
        </a>
        <a href={resourcesHref(run.id, on)} className={linkClass}>
          Resources, peaks and averages
        </a>
        <a href={reportHref(run.id, on)} className={linkClass}>
          Morning report
        </a>
        <a href={logsHref(run.id, on)} className={linkClass}>
          Logs
        </a>
        {run.state === "running" && (
          <Button variant="ghost" className="border border-line" disabled={stopping} onClick={onStop}>
            Stop run
          </Button>
        )}
        {canContinue && (
          <Button disabled={continuing} onClick={onContinue}>
            Continue
          </Button>
        )}
      </nav>
    </Card>
  );
}

// Pending lists the decisions still to come to an end for the run's tickets:
// open ones wait in Needs you, and an answer the run ended before applying
// says so with the command that applies it.
function Pending({ decisions }: { decisions: PersonDecision[] }) {
  return (
    <ul aria-label="Decisions still open for its tickets" className="m-0 flex list-none flex-col gap-1 p-0 text-[13px]">
      {decisions.map((d) => {
        const about = `Decision ${d.id} for ${d.tickets.join(", ")}`;
        if (d.state === "open") {
          return (
            <li key={d.id}>
              <a href="#/needs">
                {about}: {d.question}
              </a>
            </li>
          );
        }
        return (
          <li key={d.id} className={d.not_applied ? "text-[#991B1B]" : "text-muted"}>
            {about}, answered by {d.answered_by ?? "a person"}: {d.not_applied ?? "to be applied"}
          </li>
        );
      })}
    </ul>
  );
}

function when(at: string): string {
  return new Intl.DateTimeFormat("en-GB", { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" }).format(new Date(at));
}
