import type { ReactNode } from "react";
import type { ApiClient } from "@/api/client";
import type { AgentLoad, Machine, PlanUsage, Run, RunResources, TicketLoad } from "@/api/types";
import { memory } from "@/board/board";
import { Card } from "@/components/ui/card";
import { roleLabel } from "@/pages/ticket/format";
import { ticketHref } from "@/routes";
import type { Subscribe } from "@/shell/useShell";
import { cpus, heaviestFirst, limits, machineRows, windowView } from "./model";
import { useNow, useResources } from "./useResources";

interface Props {
  client: ApiClient;
  subscribe: Subscribe;
  run?: number; // the run the address names; the latest when none
}

const head = "px-3 py-2.5 font-semibold first:pl-4.5 last:pr-4.5";
const cell = "px-3 py-3 first:pl-4.5 last:pr-4.5";

// ResourcesPage is what is using the machine and the plan: the machine,
// each agent and ticket stack, plan usage and the run's limits, and the
// run's peaks per ticket.
export function ResourcesPage({ client, subscribe, run }: Props) {
  const ref = run ?? "latest";
  const data = useResources(client, subscribe, ref);
  const now = useNow();
  const id = data.run?.id ?? run;
  return (
    <>
      <h1 className="m-0 text-2xl font-bold tracking-tight">{id ? `Resources · run ${id}` : "Resources"}</h1>
      {data.error && (
        <p role="alert" className="m-0 rounded-[14px] border border-[#FED7AA] bg-[#FFEDD5] p-4 text-[#9A3412]">
          {data.error}
        </p>
      )}
      {data.sample === null && (
        <Card>
          <p className="m-0 text-muted">No reading yet. A run takes its first once it starts building.</p>
        </Card>
      )}
      {data.sample && (
        <>
          {data.sample.machine && <MachineCard machine={data.sample.machine} />}
          <PlanCard plan={data.sample.plan} run={data.run} now={now} />
          <AgentTable agents={data.sample.agents ?? []} />
          <TicketTable tickets={data.sample.tickets ?? []} run={id} />
        </>
      )}
      {data.sample === null && <PlanCard run={data.run} now={now} />}
      {data.peaks && <PeakTable peaks={data.peaks} />}
    </>
  );
}

function MachineCard({ machine }: { machine: Machine }) {
  return (
    <Card role="region" aria-labelledby="machine-heading" className="flex flex-col gap-4">
      <h2 id="machine-heading" className="m-0 text-[15px] font-semibold">
        Machine
      </h2>
      <div className="grid gap-4 sm:grid-cols-2">
        {machineRows(machine).map((r) => (
          <div key={r.label} className="flex flex-col gap-1.5">
            <div className="flex items-baseline justify-between gap-2">
              <span id={machineID(r.label)} className="text-sm text-muted">
                {r.label}
              </span>
              <span>
                <span className="text-xl font-bold tracking-tight">{r.value}</span> <span className="text-sm text-muted">{r.note}</span>
              </span>
            </div>
            {r.pct !== null && <Meter pct={r.pct} labelledBy={machineID(r.label)} />}
          </div>
        ))}
      </div>
    </Card>
  );
}

// machineID is a row's label as an element id: aria-labelledby reads a
// space as between two ids, so "Docker memory" is written with a dash.
function machineID(label: string): string {
  return `machine-${label.replace(/\s+/g, "-")}`;
}

function Meter({ pct, labelledBy }: { pct: number; labelledBy: string }) {
  return (
    <div
      role="progressbar"
      aria-labelledby={labelledBy}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={pct}
      className="h-2 overflow-hidden rounded bg-accent-soft"
    >
      <div className="h-full bg-accent" style={{ width: `${pct}%` }} />
    </div>
  );
}

function PlanCard({ plan, run, now }: { plan?: PlanUsage; run?: Run; now: number }) {
  const windows = plan?.windows ?? [];
  const limitRows = run ? limits(run) : [];
  return (
    <Card role="region" aria-labelledby="plan-heading" className="flex flex-col gap-4">
      <h2 id="plan-heading" className="m-0 text-[15px] font-semibold">
        Plan usage
      </h2>
      {windows.length === 0 ? (
        <p className="m-0 text-muted">No plan usage yet. The CLI reports it during an agent turn.</p>
      ) : (
        <ul className="m-0 flex list-none flex-col gap-4 p-0">
          {windows.map((w) => {
            const v = windowView(w, now);
            const labelId = `window-${w.name}`;
            return (
              <li key={w.name} className="flex flex-col gap-1.5">
                <div className="flex flex-wrap items-baseline justify-between gap-2">
                  <span id={labelId}>
                    <span className="font-semibold">{v.label}</span> <span className="text-sm text-muted">· {v.model}</span>
                  </span>
                  <span className={v.pct === null ? "text-sm text-muted" : "font-semibold"}>{v.used}</span>
                </div>
                {v.pct !== null && <Meter pct={v.pct} labelledBy={labelId} />}
                <span className="text-xs text-muted">{v.resets}</span>
              </li>
            );
          })}
        </ul>
      )}
      {limitRows.length > 0 && (
        <dl className="m-0 grid gap-x-4 gap-y-1 border-t border-line pt-3 text-sm sm:grid-cols-[auto_1fr]">
          {limitRows.map((l) => (
            <div key={l.label} className="contents">
              <dt className="text-muted">{l.label}</dt>
              <dd className="m-0 font-semibold">{l.value}</dd>
            </div>
          ))}
        </dl>
      )}
    </Card>
  );
}

// Table is a card holding a table that scrolls inside it, so the page
// never scrolls sideways.
function Table({ id, title, columns, empty, children }: { id: string; title: string; columns: string[]; empty?: string; children: ReactNode }) {
  return (
    <section className="min-w-0 overflow-hidden rounded-[14px] border border-line bg-card">
      <h2 id={id} className="m-0 border-b border-line px-4.5 py-3.5 text-[15px] font-semibold">
        {title}
      </h2>
      <div className="overflow-x-auto">
        <table aria-labelledby={id} className="w-full min-w-[560px] border-collapse">
          <thead>
            <tr className="text-left text-xs text-muted">
              {columns.map((c) => (
                <th key={c} className={head}>
                  {c}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {children}
            {empty && (
              <tr className="border-t border-line">
                <td colSpan={columns.length} className={`${cell} text-muted`}>
                  {empty}
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </section>
  );
}

function AgentTable({ agents }: { agents: AgentLoad[] }) {
  const rows = heaviestFirst(agents, (a) => a.agent);
  return (
    <Table id="agents-heading" title="Agents" columns={["Agent", "Role", "Ticket", "CPU", "Memory"]} empty={rows.length ? undefined : "No agent is running."}>
      {rows.map((a) => (
        <tr key={a.pgid} className="border-t border-line">
          <td className={`${cell} font-mono text-[13px]`}>{a.agent}</td>
          <td className={cell}>{roleLabel(a.role)}</td>
          <td className={`${cell} font-mono text-[13px]`}>{a.ticket ?? "-"}</td>
          <td className={cell}>{cpus(a.cpu_percent)}</td>
          <td className={cell}>{memory(a.memory_bytes)}</td>
        </tr>
      ))}
    </Table>
  );
}

function TicketTable({ tickets, run }: { tickets: TicketLoad[]; run?: number }) {
  const rows = heaviestFirst(tickets, (t) => t.ticket);
  return (
    <Table
      id="tickets-heading"
      title="Ticket stacks"
      columns={["Ticket", "Agents", "Stack", "Total CPU", "Total memory"]}
      empty={rows.length ? undefined : "No ticket is using the machine."}
    >
      {rows.map((t) => (
        <tr key={t.ticket} className="border-t border-line">
          <td className={cell}>
            <a href={ticketHref(t.ticket, run ?? "latest")} className="font-mono text-[13px] font-medium">
              {t.ticket}
            </a>
          </td>
          <td className={cell}>
            {cpus(t.agents.cpu_percent)}, {memory(t.agents.memory_bytes)}
          </td>
          <td className={cell}>
            {t.stack.memory_bytes > 0 ? `${cpus(t.stack.cpu_percent)}, ${memory(t.stack.memory_bytes)}` : "-"}
            {t.stack_health && <div className="text-xs text-muted">{t.stack_health}</div>}
          </td>
          <td className={cell}>{cpus(t.cpu_percent)}</td>
          <td className={cell}>{memory(t.memory_bytes)}</td>
        </tr>
      ))}
    </Table>
  );
}

function PeakTable({ peaks }: { peaks: RunResources }) {
  const rows = [...peaks.tickets].sort((a, b) => b.peak_memory_bytes - a.peak_memory_bytes || a.ticket.localeCompare(b.ticket));
  return (
    <div id="peaks" className="min-w-0">
      <Table
        id="peaks-heading"
        title={`Peaks and averages over the run${peaks.samples ? `, ${peaks.samples} samples` : ""}`}
        columns={["Ticket", "Peak CPU", "Average CPU", "Peak memory", "Average memory", "Samples"]}
        empty={rows.length ? undefined : "No samples in this run yet."}
      >
        {rows.map((t) => (
          <tr key={t.ticket} className="border-t border-line">
            <td className={`${cell} font-mono text-[13px]`}>{t.ticket}</td>
            <td className={cell}>{cpus(t.peak_cpu_percent ?? 0)}</td>
            <td className={cell}>{cpus(t.avg_cpu_percent ?? 0)}</td>
            <td className={cell}>{memory(t.peak_memory_bytes)}</td>
            <td className={cell}>{memory(t.avg_memory_bytes ?? 0)}</td>
            <td className={cell}>{t.samples ?? 0}</td>
          </tr>
        ))}
      </Table>
    </div>
  );
}
