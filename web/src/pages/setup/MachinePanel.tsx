import { useEffect, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { TicketTiming, WorkerFigure, WorkerPanel as Panel, WorkerTimings } from "@/api/fleet";
import { ticketHref } from "@/routes";
import { alertClass, message } from "./common";

const stepNames: Record<string, string> = {
  start: "Start",
  stack: "Stack up",
  build: "Build",
  checks: "Checks",
  review: "Review",
  pr: "Pull request",
};

export const duration = (s: number) => {
  const m = Math.floor(s / 60);
  const sec = Math.round(s % 60);
  return m > 0 ? `${m} min ${sec} s` : `${sec} s`;
};

// MachinePanel is a machine's panel, opened in place under its row:
// the tickets it builds now, each opening in place with its
// steps; charts of its figures over the last day; its history of joins,
// changes, drops and pauses; and its speed against the conductor per repo,
// with each ticket's step timings. It reads again on each tick of the list.
export function MachinePanel({ name, client, tick }: { name: string; client: ApiClient; tick: number }) {
  const [panel, setPanel] = useState<Panel>();
  const [error, setError] = useState<string>();
  useEffect(() => {
    let alive = true;
    client.workerPanel(name).then(
      (p) => alive && (setPanel(p), setError(undefined)),
      (err: unknown) => alive && setError(`${message(err)}. The panel tries again with the list.`),
    );
    return () => {
      alive = false;
    };
  }, [client, name, tick]);
  return (
    <section id={`panel-${name}`} aria-label={`Panel: ${name}`} className="flex min-w-0 flex-col gap-3 rounded-lg bg-accent-soft/40 p-3">
      {error && (
        <p role="alert" className={alertClass}>
          {error}
        </p>
      )}
      {!panel && !error && <p className="m-0 text-sm">Reading {name}&apos;s panel…</p>}
      {panel && (
        <>
          <LiveTickets panel={panel} />
          <Charts figures={panel.figures} />
          <History panel={panel} />
          <Speed panel={panel} />
        </>
      )}
    </section>
  );
}

function LiveTickets({ panel }: { panel: Panel }) {
  const [open, setOpen] = useState<string>();
  const live = panel.row.building;
  return (
    <div>
      <h3 className="m-0 text-sm font-semibold">Tickets it builds now</h3>
      {live.length === 0 && <p className="m-0 text-sm">None now.</p>}
      <ul aria-label="Tickets it builds now" className="m-0 flex list-none flex-col gap-1 p-0">
        {live.map((t) => {
          const timing = panel.timings.tickets.find((x) => x.ticket === t.ticket && x.run === t.run);
          const isOpen = open === t.ticket;
          return (
            <li key={t.ticket} className="flex flex-col gap-1">
              <button
                type="button"
                aria-expanded={isOpen}
                onClick={() => setOpen(isOpen ? undefined : t.ticket)}
                title={`${isOpen ? "Close" : "Open"} ${t.ticket} here`}
                className="min-h-10 self-start rounded-lg border border-line px-3 text-sm font-semibold focus-visible:outline-2 focus-visible:outline-accent"
              >
                {t.ticket}
              </button>
              {isOpen && (
                <div role="region" aria-label={`Ticket ${t.ticket}`} className="flex flex-col gap-1 text-sm">
                  <p className="m-0">
                    Run {t.run}, on {panel.row.name} since {new Date(t.since).toLocaleString()}.
                  </p>
                  {timing ? <Steps timing={timing} /> : <p className="m-0">No step timed yet.</p>}
                  <a href={ticketHref(t.ticket, t.run)} className="underline">
                    Open {t.ticket} in Work
                  </a>
                </div>
              )}
            </li>
          );
        })}
      </ul>
    </div>
  );
}

function Steps({ timing }: { timing: TicketTiming }) {
  return (
    <table aria-label={`Steps of ${timing.ticket}`} className="text-sm">
      <thead>
        <tr>
          <th className="pr-3 text-left">Step</th>
          <th className="text-left">Took</th>
        </tr>
      </thead>
      <tbody>
        {timing.steps.map((s) => (
          <tr key={s.step + s.started_at}>
            <td className="pr-3">{stepNames[s.step] ?? s.step}</td>
            <td>
              {duration(s.seconds)}
              {s.ended_at ? "" : " so far"}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

// charts are the figures charted, one measure each, so none shares an
// axis with another.
const charts: { key: keyof WorkerFigure; label: string; unit: string }[] = [
  { key: "slots_busy", label: "Slots in use", unit: "" },
  { key: "load", label: "Load", unit: "" },
  { key: "memory_free_mb", label: "Free memory", unit: " MB" },
  { key: "round_trip_ms", label: "Round trip", unit: " ms" },
];

function Charts({ figures }: { figures: WorkerFigure[] }) {
  return (
    <div>
      <h3 className="m-0 text-sm font-semibold">Resources over the last day</h3>
      {figures.length === 0 ? (
        <p className="m-0 text-sm">No figures reported yet.</p>
      ) : (
        <>
          <div className="grid grid-cols-[repeat(auto-fit,minmax(12rem,1fr))] gap-3">
            {charts.map((c) => (
              <Spark key={c.key} label={c.label} unit={c.unit} points={figures.map((f) => ({ at: f.at, v: Number(f[c.key]) }))} />
            ))}
          </div>
          <details className="text-sm">
            <summary className="cursor-pointer">Figures as a table</summary>
            <table aria-label="Figures" className="text-sm">
              <thead>
                <tr>
                  <th className="pr-2 text-left">At</th>
                  {charts.map((c) => (
                    <th key={c.key} className="pr-2 text-left">
                      {c.label}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {figures.map((f) => (
                  <tr key={f.at}>
                    <td className="pr-2">{new Date(f.at).toLocaleTimeString()}</td>
                    {charts.map((c) => (
                      <td key={c.key} className="pr-2">
                        {f[c.key]}
                        {c.unit}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </details>
        </>
      )}
    </div>
  );
}

// Spark is one measure over time: a 2px line on a recessive baseline,
// the latest value labelled, each reading a hover target with its value.
function Spark({ label, unit, points }: { label: string; unit: string; points: { at: string; v: number }[] }) {
  const w = 200;
  const h = 48;
  const max = Math.max(...points.map((p) => p.v), 1);
  const x = (i: number) => (points.length === 1 ? w / 2 : (i / (points.length - 1)) * w);
  const y = (v: number) => h - 4 - (v / max) * (h - 8);
  const last = points[points.length - 1];
  const fmt = (v: number) => `${Number.isInteger(v) ? v : v.toFixed(2)}${unit}`;
  return (
    <figure className="m-0 flex min-w-0 flex-col gap-1">
      <figcaption className="text-sm">
        {label}: {last ? fmt(last.v) : "none"} now, peak {fmt(max)}
      </figcaption>
      <svg
        role="img"
        aria-label={`${label} over the last day: ${last ? fmt(last.v) : "none"} now, peak ${fmt(max)}`}
        viewBox={`0 0 ${w} ${h}`}
        className="h-12 w-full text-accent"
        preserveAspectRatio="none"
      >
        <line x1={0} y1={h - 4} x2={w} y2={h - 4} className="stroke-line" strokeWidth={1} />
        <polyline
          fill="none"
          stroke="currentColor"
          strokeWidth={2}
          strokeLinejoin="round"
          strokeLinecap="round"
          vectorEffect="non-scaling-stroke"
          points={points.map((p, i) => `${x(i)},${y(p.v)}`).join(" ")}
        />
        {points.map((p, i) => (
          <rect key={p.at} x={x(i) - 4} y={0} width={8} height={h} fill="transparent">
            <title>
              {new Date(p.at).toLocaleTimeString()}: {fmt(p.v)}
            </title>
          </rect>
        ))}
      </svg>
    </figure>
  );
}

function History({ panel }: { panel: Panel }) {
  const h = [...panel.row.history].reverse();
  return (
    <div>
      <h3 className="m-0 text-sm font-semibold">History</h3>
      <ul aria-label={`History of ${panel.row.name}`} className="m-0 flex list-none flex-col gap-0.5 p-0 text-sm">
        {h.length === 0 && <li>Nothing recorded yet.</li>}
        {h.map((e, i) => (
          <li key={i}>
            {new Date(e.at).toLocaleString()}: {e.what} by {e.by}
            {e.detail ? `: ${e.detail}` : ""}
          </li>
        ))}
      </ul>
    </div>
  );
}

function Speed({ panel }: { panel: Panel }) {
  const t = panel.timings;
  return (
    <div>
      <h3 className="m-0 text-sm font-semibold">Speed against the conductor</h3>
      {t.speed.length === 0 && <p className="m-0 text-sm">No ticket finished on {panel.row.name} yet.</p>}
      <ul aria-label="Speed per repo" className="m-0 flex list-none flex-col gap-0.5 p-0 text-sm">
        {t.speed.map((s) => (
          <li key={s.repo}>{s.says}</li>
        ))}
      </ul>
      <TimingsTable timings={t} label={`Step timings on ${panel.row.name}`} />
    </div>
  );
}

// TimingsTable is each ticket's time per step and in all, as built on the
// machine the timings are of.
export function TimingsTable({ timings: t, label }: { timings: WorkerTimings; label: string }) {
  return (
    <>
      {t.tickets.length > 0 && (
        <div className="overflow-x-auto">
          <table aria-label={label} className="text-sm">
            <thead>
              <tr>
                <th className="pr-2 text-left">Ticket</th>
                {Object.values(stepNames).map((n) => (
                  <th key={n} className="pr-2 text-left">
                    {n}
                  </th>
                ))}
                <th className="text-left">Total</th>
              </tr>
            </thead>
            <tbody>
              {t.tickets.map((tt) => (
                <tr key={`${tt.run}-${tt.ticket}`}>
                  <td className="pr-2">{tt.ticket}</td>
                  {Object.keys(stepNames).map((k) => {
                    const s = tt.steps.find((x) => x.step === k);
                    return (
                      <td key={k} className="pr-2">
                        {s ? duration(s.seconds) : "-"}
                      </td>
                    );
                  })}
                  <td>
                    {duration(tt.seconds)}
                    {tt.done ? "" : " so far"}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </>
  );
}

// ConductorTimings are the step timings of the tickets this machine, the
// conductor, built, read again with the list, so a ticket built here can
// be set beside one built on a worker.
export function ConductorTimings({ client, tick }: { client: ApiClient; tick: number }) {
  const [t, setT] = useState<WorkerTimings>();
  useEffect(() => {
    let alive = true;
    client.workerTimings("conductor").then(
      (x) => alive && setT(x),
      () => undefined,
    );
    return () => {
      alive = false;
    };
  }, [client, tick]);
  if (!t || t.tickets.length === 0) return null;
  return (
    <details className="text-sm">
      <summary className="cursor-pointer font-semibold">Step timings of tickets built on this machine (the conductor)</summary>
      <TimingsTable timings={t} label="Step timings on the conductor" />
    </details>
  );
}
