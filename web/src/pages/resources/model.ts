import type { Load, Machine, PlanWindow, Run } from "@/api/types";
import { memory } from "@/board/board";

// heaviestFirst is rows by memory, then CPU, most first; ties go by name so
// rows keep their place between refreshes. The server sorts by memory too,
// but a page refreshed live must not reorder rows that are level.
export function heaviestFirst<T extends Load>(rows: T[], name: (r: T) => string): T[] {
  return [...rows].sort(
    (a, b) => b.memory_bytes - a.memory_bytes || b.cpu_percent - a.cpu_percent || name(a).localeCompare(name(b)),
  );
}

// cpus writes a percent of one CPU as CPUs: 250 is 2.5 CPUs.
export function cpus(percent: number): string {
  const n = Math.round(percent) / 100;
  return `${n} CPU${n === 1 ? "" : "s"}`;
}

export interface MachineRow {
  label: string;
  value: string;
  note: string;
  pct: number | null; // share of the machine, or null when its size is unknown
}

export function machineRows(m: Machine): MachineRow[] {
  const share = (used: number, total: number) => (total > 0 ? clampPct(used / total) : null);
  const rows: MachineRow[] = [
    { label: "CPU", value: cpus(m.cpu_percent), note: m.cpus > 0 ? `of ${m.cpus}` : "", pct: share(m.cpu_percent, m.cpus * 100) },
    {
      label: "Memory",
      value: memory(m.memory_bytes),
      note: m.memory_total_bytes > 0 ? `of ${memory(m.memory_total_bytes)}` : "",
      pct: share(m.memory_bytes, m.memory_total_bytes),
    },
  ];
  // Docker on a Mac runs in a VM capped below the Mac's memory, so a stack
  // can run out while the Mac has room: its limit is shown on its own.
  if (m.docker) {
    rows.push({
      label: "Docker memory",
      value: memory(m.docker.used_bytes),
      note: `of ${memory(m.docker.total_bytes)}`,
      pct: share(m.docker.used_bytes, m.docker.total_bytes),
    });
  }
  return rows;
}

export interface WindowView {
  label: string;
  model: string;
  used: string;
  pct: number | null; // null: no figure since the window reset
  resets: string;
}

const spans: Record<string, string> = { five_hour: "5-hour window", seven_day: "7-day window" };

// windowView is one plan usage window as the page shows it. The CLI only
// reports during an agent turn, so a window that has reset since has no
// figure until the next turn: it says so rather than show 0%.
export function windowView(w: PlanWindow, now: number): WindowView {
  const span = Object.keys(spans).find((s) => w.name === s || w.name.startsWith(`${s}_`));
  const left = Date.parse(w.resets_at) - now;
  const pct = w.used === null ? null : clampPct(w.used);
  return {
    label: span ? (spans[span] ?? w.name) : w.name,
    model: w.model,
    used: pct === null ? "No figure yet" : `${pct}%`,
    pct,
    resets: left > 0 ? `resets in ${timeTo(left)}` : `reset ${timeTo(-left)} ago; the next agent turn reports a figure`,
  };
}

// timeTo writes a span of time the way the board does, with days for the
// weekly window.
export function timeTo(ms: number): string {
  const m = Math.floor(ms / 60_000);
  if (m < 1) return "under a minute";
  if (m < 60) return `${m} min`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ${m % 60}m`;
  return `${Math.floor(h / 24)}d ${h % 24}h`;
}

export interface Limit {
  label: string;
  value: string;
}

// limits is the plan usage limits a run enforces, none before it starts.
export function limits(r: Run): Limit[] {
  const out: Limit[] = [];
  if (r.usage_max) out.push({ label: "No new ticket starts at", value: `${clampPct(r.usage_max)}% plan usage` });
  if (r.weekly_cap) out.push({ label: "The run stops at", value: `${clampPct(r.weekly_cap)}% weekly usage` });
  return out;
}

function clampPct(f: number): number {
  return Math.round(Math.min(Math.max(f, 0), 1) * 100);
}
