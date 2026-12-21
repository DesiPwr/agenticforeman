import { Fragment, useState } from "react";
import type { WorkTicket } from "@/api/work";
import { Card } from "@/components/ui/card";
import { cn } from "@/lib/utils";
import { useOpenTicket } from "@/shell/TicketPanel";
import { serverName, stepName, took, waitsOn } from "./format";

const rowId = (t: WorkTicket) => `${t.server}/${t.run}/${t.key}`;

// ended are the stages a ticket is done in; the board lists them last.
const ended = new Set(["merged", "done", "dismissed", "moved", "cancelled"]);

// activeFirst lists tickets still under way before those that ended,
// keeping Work's order within each.
export const activeFirst = (ts: WorkTicket[]) => [...ts.filter((t) => !ended.has(t.stage)), ...ts.filter((t) => ended.has(t.stage))];

// Board is every ticket across servers and runs: its stage, what it waits
// on and why, and its total time. Its key shows each step's time, the
// slowest marked; Open shows the ticket in the side panel.
export function Board({ tickets: all }: { tickets: WorkTicket[] }) {
  const [shown, setShown] = useState<string>();
  const [stage, setStage] = useState("");
  const open = useOpenTicket();
  const stages = [...new Set(all.map((t) => t.stage))].sort();
  const tickets = activeFirst(all.filter((t) => !stage || t.stage === stage));
  return (
    <Card role="region" aria-label="Tickets" className="overflow-x-auto p-0">
      <div className="flex flex-wrap items-center justify-between gap-2 px-5 pt-4">
        <h2 className="m-0 text-base font-semibold">Tickets</h2>
        {stages.length > 1 && (
          <div role="group" aria-label="Filter tickets by state" className="flex flex-wrap gap-1.5">
            {["", ...stages].map((s) => (
              <button
                key={s || "all"}
                type="button"
                aria-pressed={s === stage}
                onClick={() => setStage(s)}
                className={cn("min-h-10 rounded-lg border px-3 text-[13px]", s === stage ? "border-accent bg-accent-soft font-semibold text-accent-ink" : "border-line")}
              >
                {s || "All"}
              </button>
            ))}
          </div>
        )}
      </div>
      {tickets.length === 0 ? (
        <p className="m-0 px-5 py-4 text-muted">{all.length === 0 ? "Nothing builds on any server." : "No ticket in this state."}</p>
      ) : (
        <table className="w-full border-collapse text-sm">
          <thead>
            <tr className="text-left text-muted">
              <th className="px-5 py-2 font-medium">Ticket</th>
              <th className="px-3 py-2 font-medium">Server</th>
              <th className="px-3 py-2 font-medium">Stage</th>
              <th className="px-3 py-2 font-medium">Waits on</th>
              <th className="px-3 py-2 font-medium">Total</th>
              <th className="px-3 py-2" />
            </tr>
          </thead>
          <tbody>
            {tickets.map((t) => {
              const id = rowId(t);
              const expanded = shown === id;
              const name = `${t.key} on ${serverName(t.server)}, run ${t.run}`;
              return (
                <Fragment key={id}>
                  <tr aria-label={name} className="border-t border-line align-top">
                    <td className="px-5 py-2">
                      <button
                        type="button"
                        aria-expanded={expanded}
                        aria-controls={`steps-${id}`}
                        onClick={() => setShown(expanded ? undefined : id)}
                        className="font-mono font-medium text-accent-ink underline"
                      >
                        {t.key}
                      </button>
                      {t.first && (
                        <span
                          aria-label="First: takes the next free builder ahead of the rest of its run"
                          title="Takes the next free builder ahead of the rest of its run"
                          className="ml-2 rounded-md border border-accent bg-accent-soft px-1.5 py-0.5 text-xs font-semibold text-accent-ink"
                        >
                          first
                        </span>
                      )}
                      {t.pin && (
                        <span
                          aria-label={`Pinned to ${t.pin}: every turn of it builds there`}
                          title={`Every turn of it builds on ${t.pin}; afm resume ${t.key} --on any removes the pin`}
                          className="ml-2 rounded-md border border-accent bg-accent-soft px-1.5 py-0.5 text-xs font-semibold text-accent-ink"
                        >
                          pinned: {t.pin}
                        </span>
                      )}
                      <div className="text-xs text-muted">
                        run {t.run} · {t.epic}
                      </div>
                    </td>
                    <td className="px-3 py-2">{serverName(t.server)}</td>
                    <td className="px-3 py-2">{t.stage}</td>
                    <td className="px-3 py-2">
                      {t.waits ? <span className="font-semibold">{waitsOn(t.waits)}</span> : <span className="text-muted">nothing</span>}
                      {t.why && <div className="text-xs text-muted">{t.why}</div>}
                      {t.machine && (
                        <div className="text-xs text-muted">
                          Builds on {t.machine}: {t.placed_why}
                        </div>
                      )}
                    </td>
                    <td className="px-3 py-2 whitespace-nowrap">{took(t.total_seconds)}</td>
                    <td className="px-3 py-2">
                      <button
                        type="button"
                        aria-label={`Open ${name} in the side panel`}
                        onClick={() => open({ key: t.key, run: t.run, server: t.server })}
                        className="text-[13px] text-muted underline"
                      >
                        Open
                      </button>
                    </td>
                  </tr>
                  {expanded && (
                    <tr id={`steps-${id}`} className="bg-accent-soft/40">
                      <td colSpan={6} className="px-5 py-3">
                        <Steps ticket={t} />
                      </td>
                    </tr>
                  )}
                </Fragment>
              );
            })}
          </tbody>
        </table>
      )}
    </Card>
  );
}

// Steps is where a ticket's time went, step by step, the slowest marked.
function Steps({ ticket }: { ticket: WorkTicket }) {
  return (
    <ol aria-label={`Steps of ${ticket.key}`} className="m-0 flex list-none flex-wrap gap-2 p-0">
      {ticket.steps.map((s) => {
        const slowest = s.step === ticket.slowest;
        return (
          <li
            key={s.step}
            data-slowest={slowest || undefined}
            className={cn("rounded-lg border px-3 py-1.5", slowest ? "border-[#F59E0B] bg-[#FEF3C7] font-semibold text-[#92400E]" : "border-line bg-card")}
          >
            {stepName(s.step)} {took(s.seconds)}
            {slowest && " · slowest"}
          </li>
        );
      })}
    </ol>
  );
}
