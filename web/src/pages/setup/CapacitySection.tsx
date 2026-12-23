import { useEffect, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { Capacity, EpicPin } from "@/api/setup";
import { Section } from "@/components/ui/section";
import { cn } from "@/lib/utils";
import { epicHref, logsHref, reportHref } from "@/routes";
import { alertClass, message, stateBadge } from "./common";

const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;

// CapacitySection is how much work this machine takes and where it is
// watched: the machine and each project's builder limits, every server's
// version and state, the requirements documents followed with each epic's
// pinned prototype, and the reports and logs.
export function CapacitySection({ client }: { client: ApiClient }) {
  const [cap, setCap] = useState<Capacity>();
  const [epics, setEpics] = useState<EpicPin[]>();
  const [error, setError] = useState<string>();
  useEffect(() => {
    client.capacity().then(setCap, (err: unknown) => setError(message(err)));
    client.epics().then(setEpics, (err: unknown) => setError(message(err)));
  }, [client]);

  return (
    <Section id="setup-capacity" title="Capacity and servers">
      <div className="flex flex-col gap-4 px-4.5 py-3.5">
        {error && (
          <p role="alert" className={alertClass}>
            {error}
          </p>
        )}
        {cap && <Machine cap={cap} />}
        {cap && <Servers cap={cap} />}
        <Documents epics={epics} />
        <div>
          <h3 className="m-0 mb-1 text-sm font-semibold">Reports and logs</h3>
          <ul className="m-0 flex list-none flex-wrap gap-x-5 p-0 text-sm">
            <li>
              <a href={reportHref()} className="text-link">
                Morning report of the latest run
              </a>
            </li>
            <li>
              <a href={logsHref()} className="text-link">
                Logs, filtered by level
              </a>
            </li>
          </ul>
        </div>
      </div>
    </Section>
  );
}

// idleFloor names a CPU idle floor in force, saying when it is the default.
const idleFloor = (floor: number, byDefault: boolean) => `${floor > 0 ? `${floor}%` : "off"}${byDefault ? " (default)" : ""}`;

// cpuText is what new agents are held on: CPU idle under its floor, or the
// load average against its cap when there is no floor or idle is unknown.
function cpuText(m: Capacity["machine"]) {
  const floor = `floor ${idleFloor(m.cpu_idle_floor, m.cpu_idle_floor_default)}`;
  if (m.cpu_idle_floor > 0 && m.cpu_idle >= 0) return `CPU ${m.cpu_idle.toFixed(0)}% idle, ${floor}`;
  return `load ${m.load.toFixed(1)} of ${m.load_cap.toFixed(0)}, CPU idle ${floor}`;
}

function Machine({ cap }: { cap: Capacity }) {
  const m = cap.machine;
  return (
    <div>
      <h3 className="m-0 mb-1 text-sm font-semibold">This machine</h3>
      <p className="m-0 text-sm">
        {m.cpus} CPUs, {m.free_memory_mb} MB free (afm keeps {m.memory_floor_mb} MB free), {cpuText(m)}.{" "}
        {m.room ? "It has room for another agent now." : `No new agent starts now: ${m.why ?? "the machine is busy"}.`}
      </p>
      <ul aria-label="Builder limits" className="m-0 mt-1 list-none p-0 text-sm text-muted">
        {cap.projects.map((p) => (
          <li key={p.name}>
            {p.name}: {plural(p.builders, "builder")}, {p.qa} QA, {plural(p.reviewers, "reviewer")}, {p.max_agents} agents at most, CPU idle floor{" "}
            {idleFloor(p.cpu_idle_floor, p.cpu_idle_floor_default)}
          </li>
        ))}
      </ul>
    </div>
  );
}

function Servers({ cap }: { cap: Capacity }) {
  return (
    <div>
      <h3 className="m-0 mb-1 text-sm font-semibold">Servers</h3>
      <ul aria-label="Servers" className="m-0 flex list-none flex-col gap-1 p-0 text-sm">
        {cap.servers.map((s) => (
          <li key={s.name || "this"} className="flex flex-wrap items-center gap-2">
            <span className={cn("rounded-full px-2.5 py-0.5 text-xs font-semibold", stateBadge[s.state].badge)}>{stateBadge[s.state].label}</span>
            <span className="font-semibold">{s.name || "this server"}</span>
            {s.this && s.name && <span className="text-muted">(this server)</span>}
            {s.version && <span className="font-mono text-muted">{s.version}</span>}
            {s.detail && <span className="text-muted">{s.detail}</span>}
          </li>
        ))}
      </ul>
    </div>
  );
}

function Documents({ epics }: { epics?: EpicPin[] }) {
  return (
    <div>
      <h3 className="m-0 mb-1 text-sm font-semibold">Requirements documents followed</h3>
      {epics?.length === 0 && <p className="m-0 text-sm text-muted">None yet. Intake follows one when you start an epic.</p>}
      <ul aria-label="Requirements documents" className="m-0 flex list-none flex-col gap-1 p-0 text-sm">
        {epics?.map((e) => (
          <li key={e.epic} className="flex flex-wrap gap-x-3">
            <span className="font-semibold">{e.name}</span>
            {e.latest && <span>v{e.latest}</span>}
            <a href={epicHref(e.epic)} className="text-link">
              {e.epic}
            </a>
            <span className="text-muted">
              {e.prototype ? (
                <>
                  prototype pinned at <code className="font-mono">{e.prototype}</code>
                </>
              ) : (
                "no prototype pinned"
              )}
            </span>
          </li>
        ))}
      </ul>
    </div>
  );
}
