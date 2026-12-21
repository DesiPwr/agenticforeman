import type { Performance } from "@/api/types";
import { ScrollBody } from "@/components/ui/scroll-body";
import { duration, memory, money } from "./board";

const nsPerMs = 1_000_000;
const cell = "px-3 py-2.5";

// steps are the per-ticket columns, in the order a ticket goes through them.
const steps: [string, string][] = [
  ["build", "Build"],
  ["checks", "Checks"],
  ["qa", "QA"],
  ["review", "Review"],
  ["ci", "CI"],
  ["approval", "Approval"],
  ["merge", "Merge"],
  ["held", "Held"],
  ["stalled", "Stalled"],
  ["queued", "Queued"],
];
const stepName = Object.fromEntries(steps);

const span = (ns: number) => duration(ns / nsPerMs);
const pct = (share: number) => `${Math.round(share * 100)}%`;

// RunPerformance is the run's Performance section: how the wall clock was
// spent, each ticket's steps, concurrency, resources and time lost to stalls.
export function RunPerformance({ perf }: { perf: Performance }) {
  const c = perf.concurrency;
  const r = perf.resources;
  return (
    <section aria-labelledby="performance-heading" className="flex min-w-0 flex-col gap-3 rounded-[14px] border border-line bg-card px-4.5 py-3.5">
      <h2 id="performance-heading" className="m-0 text-[15px] font-semibold">
        Performance
      </h2>
      {!perf.from ? (
        <p className="m-0 text-muted">No ticket has started building.</p>
      ) : (
        <>
          <ul className="m-0 flex list-none flex-col gap-1 p-0 text-sm wrap-anywhere">
            <li>Wall clock {span(perf.wall_clock)}, first build to {perf.finished > 0 ? "last merge" : "last event"}</li>
            <li>
              Working {span(perf.working)}, waiting on people {span(perf.waiting_on_people)}, neither {span(perf.neither)}
            </li>
            <li>
              Summed over tickets: {span(perf.ticket_working)} working, {span(perf.ticket_waiting)} waiting on people,{" "}
              {span(perf.ticket_stalled)} stalled for afm reasons
            </li>
            <li>
              Tickets finished: {perf.finished}, {perf.tickets_per_day.toFixed(1)} per day of working time
            </li>
            <li>
              {c.builders} builders and {c.max_agents} agents allowed; {c.avg_agents.toFixed(1)} agents running on average,{" "}
              {c.peak_agents} at peak
            </li>
            <li>
              Builders idle {pct(c.idle_plan + c.idle_capacity + c.idle_no_work)}: {pct(c.idle_plan)} held back by the plan,{" "}
              {pct(c.idle_capacity)} waiting for capacity, {pct(c.idle_no_work)} with nothing left to start
            </li>
            {r.samples > 0 && (
              <li>
                Machine {r.cpus} CPUs, {memory(r.memory_bytes)} memory{r.docker_bytes > 0 ? `, Docker ${memory(r.docker_bytes)}` : ""}; CPU{" "}
                {Math.round(r.peak_cpu_percent)}% peak, {Math.round(r.avg_cpu_percent)}% average; memory {memory(r.peak_memory_bytes)} peak,{" "}
                {memory(r.avg_memory_bytes)} average
              </li>
            )}
          </ul>
          <div className="overflow-x-auto">
            <table aria-label="Time per ticket" className="w-full min-w-[900px] border-collapse text-sm">
              <thead>
                <tr className="text-left text-xs text-muted">
                  <th className={cell}>Ticket</th>
                  <th className={cell}>Total</th>
                  {steps.map(([key, name]) => (
                    <th key={key} className={cell}>
                      {name}
                    </th>
                  ))}
                  <th className={cell}>Slowest</th>
                  <th className={cell}>CI rounds</th>
                  <th className={cell}>Cost</th>
                </tr>
              </thead>
              <tbody>
                {perf.tickets.map((t) => (
                  <tr key={t.ticket} className="border-t border-line">
                    <td className={cell}>{t.ticket}</td>
                    <td className={cell}>{span(t.total)}</td>
                    {steps.map(([key]) => (
                      <td key={key} className={cell}>
                        {t.steps[key] ? span(t.steps[key]) : "-"}
                      </td>
                    ))}
                    <td className={cell}>{t.slowest ? stepName[t.slowest] : "-"}</td>
                    <td className={cell}>{t.ci_rounds}</td>
                    <td className={cell}>{money(t.cost_usd)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {r.stacks.length > 0 && (
            <p className="m-0 text-sm wrap-anywhere">
              Stack peak memory: {r.stacks.map((s) => `${s.ticket} ${memory(s.peak_memory_bytes)}`).join(", ")}
            </p>
          )}
          <div className="text-sm">
            <h3 id="stalls-heading" className="m-0 text-[13px] font-semibold">
              Lost to stalls
            </h3>
            {perf.stalls.length === 0 ? (
              <p className="m-0 text-muted">Nothing lost to stalls.</p>
            ) : (
              // A ticket can stall again and again, so the list scrolls
              // inside the card rather than growing the page.
              <ScrollBody label="Stalls" maxHeight={240}>
                <ul aria-labelledby="stalls-heading" className="m-0 list-none p-0 wrap-anywhere">
                  {perf.stalls.map((s, i) => (
                    <li key={i}>
                      {s.ticket}: {span(s.lost)}, {s.reason}
                    </li>
                  ))}
                </ul>
              </ScrollBody>
            )}
          </div>
        </>
      )}
    </section>
  );
}
