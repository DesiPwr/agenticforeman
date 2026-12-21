import type { Report } from "@/api/types";
import { duration, money, runTotals } from "./board";

// RunTotals is the row of tiles under the header.
export function RunTotals({ report }: { report: Report }) {
  const t = runTotals(report);
  const tiles = [
    {
      label: "Tickets",
      value: `${t.merged} merged`,
      note: `of ${t.tickets} ticket${t.tickets === 1 ? "" : "s"}${t.queued > 0 ? `, ${t.queued} queued` : ""}`,
    },
    {
      label: "Median time to PR",
      value: t.medianToPR === null ? "-" : duration(t.medianToPR),
      note: t.pullRequests === 0 ? "no pull requests yet" : `over ${t.pullRequests} pull request${t.pullRequests === 1 ? "" : "s"}`,
    },
    { label: "CI fix rounds", value: String(t.ciRounds), note: "across every ticket" },
    { label: "Cost, API prices", value: money(t.cost), note: `architect ${money(t.architectCost)}` },
    {
      label: "Plan to last merge",
      value: t.planToLastMerge === null ? "-" : duration(t.planToLastMerge),
      note: t.planToLastMerge === null ? "nothing merged yet" : "from plan approval",
    },
  ];
  return (
    <section aria-label="Run totals" className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
      {tiles.map((tile) => (
        <div key={tile.label} className="flex min-w-0 flex-col gap-1 rounded-xl border border-line bg-card px-4 py-3.5">
          <span className="text-xs text-muted">{tile.label}</span>
          <span className="text-2xl font-bold tracking-tight">{tile.value}</span>
          <span className="text-xs text-muted">{tile.note}</span>
        </div>
      ))}
    </section>
  );
}
