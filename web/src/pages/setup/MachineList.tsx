import { useState } from "react";
import type { ApiClient } from "@/api/client";
import type { WorkerRow } from "@/api/fleet";
import { Button } from "@/components/ui/button";
import { alertClass, message } from "./common";

// The list of machines with many of them: a count per state,
// sort, filter by state, server and free capacity, and Pause, Drain and Remove for the machines chosen,
// each first saying what it does to them and their tickets.

export type SortBy = "name" | "state" | "server" | "free";

// Capacity filters machines by free slots: "free" those with one or more,
// "full" those with none, "" every machine.
export type Capacity = "" | "free" | "full";

export interface ListView {
  sort: SortBy;
  state: string;
  server: string;
  capacity: Capacity;
}

export const allShown: ListView = { sort: "name", state: "", server: "", capacity: "" };

const everyServer = "*";
const ghost = "border border-line";
const selectClass = "min-h-10 rounded-lg border border-line bg-card px-2";

// stateOrder is how states are counted, the usual ones first.
const stateOrder = ["online", "approved", "draining", "paused", "offline", "removed"];

const free = (r: WorkerRow) => r.slots_allowed - r.slots_busy;
const serverKey = (r: WorkerRow) => (r.servers.includes(everyServer) ? "every server" : [...r.servers].sort().join(", ") || "~no server");
const serves = (r: WorkerRow, s: string) => r.servers.includes(s) || (s !== everyServer && r.servers.includes(everyServer));
const fits = (r: WorkerRow, c: Capacity) => c === "" || (c === "free" ? free(r) > 0 : free(r) <= 0);

// arrange is the rows the view shows, in its order; ties go by name.
export function arrange(rows: WorkerRow[], v: ListView): WorkerRow[] {
  const by: Record<SortBy, (a: WorkerRow, b: WorkerRow) => number> = {
    name: () => 0,
    state: (a, b) => a.state.localeCompare(b.state),
    server: (a, b) => serverKey(a).localeCompare(serverKey(b)),
    free: (a, b) => free(b) - free(a),
  };
  return rows
    .filter((r) => (v.state === "" || r.state === v.state) && (v.server === "" || serves(r, v.server)) && fits(r, v.capacity))
    .sort((a, b) => by[v.sort](a, b) || a.name.localeCompare(b.name));
}

// countText is how many machines are in each state, as "3 online, 1 paused".
export function countText(rows: WorkerRow[]): string {
  const n = new Map<string, number>();
  for (const r of rows) n.set(r.state, (n.get(r.state) ?? 0) + 1);
  const rank = (s: string) => (stateOrder.includes(s) ? stateOrder.indexOf(s) : stateOrder.length);
  return [...n.keys()]
    .sort((a, b) => rank(a) - rank(b) || a.localeCompare(b))
    .map((s) => `${n.get(s)} ${s}`)
    .join(", ");
}

type Action = "pause" | "drain" | "remove";

const verbs: Record<Action, string> = { pause: "Pause", drain: "Drain", remove: "Remove" };

// cannot says why a machine may not take the action, "" when it may.
function cannot(r: WorkerRow, a: Action): string {
  if (r.state === "removed") return `${r.name} is removed`;
  if (a !== "remove" && (r.state === "paused" || r.state === "draining")) return `${r.name} is ${r.state}`;
  return "";
}

// effect is what the action does to one machine's tickets.
function effect(r: WorkerRow, a: Action): string {
  const tickets = r.building.map((t) => t.ticket);
  if (tickets.length === 0) return `${r.name}: builds nothing now`;
  const list = tickets.join(", ");
  if (a === "drain") return `${r.name}: finishes ${list}`;
  return `${r.name}: ${list} ${tickets.length === 1 ? "comes" : "come"} back to the conductor`;
}

const plural = (n: number) => `${n} machine${n === 1 ? "" : "s"}`;

interface Ask {
  action: Action;
  names: string[];
  lines: string[];
  left: string[];
}

// ListBar is the count, sort, filters and actions on many machines above
// the list. rows are every machine joined, shown those the view shows.
export function ListBar({
  rows,
  shown,
  view,
  setView,
  picked,
  setPicked,
  client,
  onDone,
}: {
  rows: WorkerRow[];
  shown: WorkerRow[];
  view: ListView;
  setView: (v: ListView) => void;
  picked: string[];
  setPicked: (p: string[]) => void;
  client: ApiClient;
  onDone: () => void;
}) {
  const [ask, setAsk] = useState<Ask>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const states = [...new Set(rows.map((r) => r.state))].sort();
  const servers = [...new Set(rows.flatMap((r) => r.servers))].sort((a, b) => (a === everyServer ? -1 : b === everyServer ? 1 : a.localeCompare(b)));
  const shownNames = shown.map((r) => r.name);
  const allPicked = shownNames.length > 0 && shownNames.every((n) => picked.includes(n));
  const chosen = rows.filter((r) => picked.includes(r.name));

  async function prepare(action: Action) {
    setError(undefined);
    const can = chosen.filter((r) => cannot(r, action) === "");
    const left = chosen.map((r) => cannot(r, action)).filter((w) => w !== "");
    let lines: string[];
    if (action === "remove") {
      try {
        lines = await Promise.all(can.map(async (r) => (await client.removeImpact(r.name)).says));
      } catch (err) {
        setError(`${message(err)}. Nothing was removed: try again.`);
        return;
      }
    } else {
      lines = can.map((r) => effect(r, action));
    }
    setAsk({ action, names: can.map((r) => r.name), lines, left });
  }

  async function confirm(a: Ask) {
    setBusy(true);
    setError(undefined);
    const call = (name: string): Promise<unknown> => {
      switch (a.action) {
        case "pause":
          return client.pauseWorker(name);
        case "drain":
          return client.drainWorker(name);
        case "remove":
          return client.removeWorker(name);
      }
    };
    const failed: string[] = [];
    for (const name of a.names) {
      try {
        await call(name);
      } catch (err) {
        failed.push(`${name}: ${message(err)}`);
      }
    }
    setBusy(false);
    setAsk(undefined);
    setPicked(picked.filter((n) => !a.names.includes(n) || failed.some((f) => f.startsWith(`${n}: `))));
    if (failed.length > 0) setError(`${verbs[a.action]} did not take on ${plural(failed.length)}: ${failed.join("; ")}. Try those again.`);
    onDone();
  }

  return (
    <div role="group" aria-label="Machines list" className="flex flex-col gap-2">
      <p role="status" aria-label="Machines by state" className="m-0 text-sm font-semibold">
        {countText(rows)}
      </p>
      <div className="flex flex-wrap items-center gap-3 text-sm">
        <label className="flex items-center gap-1">
          Sort by
          <select aria-label="Sort machines by" value={view.sort} onChange={(e) => setView({ ...view, sort: e.target.value as SortBy })} className={selectClass}>
            <option value="name">name</option>
            <option value="state">state</option>
            <option value="server">server</option>
            <option value="free">free capacity</option>
          </select>
        </label>
        <label className="flex items-center gap-1">
          State
          <select aria-label="Show state" value={view.state} onChange={(e) => setView({ ...view, state: e.target.value })} className={selectClass}>
            <option value="">All states</option>
            {states.map((s) => (
              <option key={s} value={s}>
                {s}
              </option>
            ))}
          </select>
        </label>
        <label className="flex items-center gap-1">
          Server
          <select aria-label="Show server" value={view.server} onChange={(e) => setView({ ...view, server: e.target.value })} className={selectClass}>
            <option value="">All servers</option>
            {servers.map((s) => (
              <option key={s} value={s}>
                {s === everyServer ? "Serves every server" : s}
              </option>
            ))}
          </select>
        </label>
        <label className="flex items-center gap-1">
          Free capacity
          <select
            aria-label="Show free capacity"
            value={view.capacity}
            onChange={(e) => setView({ ...view, capacity: e.target.value as Capacity })}
            className={selectClass}
          >
            <option value="">Any free capacity</option>
            <option value="free">Has free slots</option>
            <option value="full">No free slot</option>
          </select>
        </label>
        <span className="text-muted">
          {shown.length} of {plural(rows.length)} shown
        </span>
      </div>
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <label className="flex min-h-10 items-center gap-2">
          <input
            type="checkbox"
            aria-label="Choose all shown"
            className="size-5"
            checked={allPicked}
            onChange={() => setPicked(allPicked ? picked.filter((n) => !shownNames.includes(n)) : [...new Set([...picked, ...shownNames])])}
          />
          Choose all shown
        </label>
        <span className="text-muted">{picked.length} chosen</span>
        {(["pause", "drain", "remove"] as const).map((a) => (
          <Button
            key={a}
            variant="ghost"
            className={ghost}
            disabled={busy || chosen.length === 0}
            onClick={() => void prepare(a)}
            title={`${verbs[a]} the chosen machines: first see what it does to them`}
          >
            {verbs[a]} chosen
          </Button>
        ))}
      </div>
      {error && (
        <p role="alert" className={alertClass}>
          {error}
        </p>
      )}
      {ask && <AskPanel ask={ask} busy={busy} onConfirm={() => void confirm(ask)} onKeep={() => setAsk(undefined)} />}
    </div>
  );
}

const what: Record<Action, string> = {
  pause: "They take no work, and the tickets they build come back to the conductor.",
  drain: "They finish the tickets they build, take no new ones, then pause.",
  remove: "This cannot be undone: each joins again only by a new link.",
};

function AskPanel({ ask, busy, onConfirm, onKeep }: { ask: Ask; busy: boolean; onConfirm: () => void; onKeep: () => void }) {
  const verb = verbs[ask.action];
  const n = ask.names.length;
  return (
    <div role="group" aria-label={`${verb} ${plural(n)}?`} className="flex flex-col gap-2 rounded-lg border border-line p-3 text-sm">
      <p className="m-0 font-semibold">
        {verb} {ask.names.join(", ") || "no machine"}. {what[ask.action]}
      </p>
      <ul className="m-0 list-disc pl-5">
        {ask.lines.map((l) => (
          <li key={l}>{l}</li>
        ))}
      </ul>
      {ask.left.length > 0 && <p className="m-0">Left out: {ask.left.join("; ")}.</p>}
      <div className="flex flex-wrap gap-2">
        <Button disabled={busy || n === 0} onClick={onConfirm}>
          {verb} {plural(n)}
        </Button>
        <Button variant="ghost" className={ghost} onClick={onKeep}>
          Keep them
        </Button>
      </div>
    </div>
  );
}

// PickBox chooses one machine for the actions on many.
export function PickBox({ name, picked, setPicked }: { name: string; picked: string[]; setPicked: (p: string[]) => void }) {
  const on = picked.includes(name);
  return (
    <input
      type="checkbox"
      aria-label={`Choose ${name}`}
      className="size-5"
      checked={on}
      onChange={() => setPicked(on ? picked.filter((n) => n !== name) : [...picked, name])}
    />
  );
}
