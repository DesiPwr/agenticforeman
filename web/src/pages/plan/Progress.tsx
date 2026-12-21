import type { PlanProgress } from "@/api/types";
import { Section } from "@/components/ui/section";
import { cn } from "@/lib/utils";
import { elapsed } from "@/pages/intake/epic";
import { detail } from "./Sections";

const cell = "px-3 py-3 align-top";

// planningLine says how far a plan being made has got and for how long,
// as "Planning, 11 of 25 tickets, for 4 min".
export function planningLine(p: PlanProgress, now = Date.now()): string {
  return `Planning, ${p.planned} of ${p.total} tickets, for ${elapsed(p.started_at, now)}`;
}

// Progress is a plan being made, as far as the architect has got: the
// tickets planned of the total, what it asks now, and its decision on each
// ticket so far.
export function Progress({ progress: p }: { progress: PlanProgress }) {
  return (
    <Section id="plan-progress" title="Planning progress">
      <div className="flex flex-col gap-1 px-4.5 py-3.5">
        <p role="status" className="m-0 font-semibold">
          {planningLine(p)}
        </p>
        {p.question && <p className="m-0 text-muted">Asking: {p.question}</p>}
      </div>
      {p.tickets.length > 0 && (
        <div className="overflow-x-auto">
          <table className="w-full min-w-[640px] border-collapse">
            <thead>
              <tr className="text-left text-xs text-muted">
                <th className={cell}>Ticket</th>
                <th className={cell}>Size</th>
                <th className={cell}>Surfaces</th>
              </tr>
            </thead>
            <tbody>
              {p.tickets.map((t) => (
                <tr key={t.key} className="border-t border-line">
                  <td className={cn(cell, "font-mono font-medium")}>{t.key}</td>
                  <td className={cell}>{t.size || "-"}</td>
                  <td className={cell}>
                    {t.held ? (
                      <>Held for a person: {t.held}</>
                    ) : (
                      <ul className="m-0 list-none p-0">
                        {detail({ ...t, waits_for_contracts: [], waits_for_tickets: [], builds_on_base: [] }).map((d) => (
                          <li key={d}>{d}</li>
                        ))}
                      </ul>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Section>
  );
}
