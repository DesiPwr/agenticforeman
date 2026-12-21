import { useRef, useState, type ReactNode } from "react";
import type { ApiClient } from "@/api/client";
import type { WorkerImpact, WorkerRow } from "@/api/fleet";
import type { WorkerAllowance } from "@/api/setup";
import { Button } from "@/components/ui/button";
import { alertClass, message } from "./common";
import { MachinePanel } from "./MachinePanel";

const ghost = "border border-line";
const when = (iso?: string) => (iso ? new Date(iso).toLocaleString() : "never");

// A change saved from the row, with what it was before, for Undo.
interface Saved {
  what: string;
  before: WorkerAllowance;
  undone?: boolean;
}

// MachineRow is one machine in Setup's remote resources: its
// owner, state and live dot, servers, slots in use of allowed, what it
// builds, when it was last seen and why it is or is not getting work.
// Every setting is changed on the row and saved at once, with a
// confirmation and Undo; Pause, Drain and Remove are one click away, and
// Remove first says what it affects. Open shows its panel in place.
// pick, when given, is shown first: the list's checkbox choosing the
// machine for an action on many at once.
export function MachineRow({
  row,
  client,
  onChanged,
  tick,
  extra,
  pick,
}: {
  row: WorkerRow;
  client: ApiClient;
  onChanged: () => void;
  tick: number;
  extra?: ReactNode;
  pick?: ReactNode;
}) {
  const [saved, setSaved] = useState<Saved>();
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [impact, setImpact] = useState<WorkerImpact>();
  const [open, setOpen] = useState(false);
  const name = row.name;
  const removed = row.state === "removed";

  async function act(what: () => Promise<unknown>, fix: string): Promise<boolean> {
    setBusy(true);
    setError(undefined);
    try {
      await what();
      onChanged();
      return true;
    } catch (err) {
      setError(`${message(err)}. ${fix}`);
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function change(c: WorkerAllowance, what: string, before: WorkerAllowance) {
    if (await act(() => client.changeWorker(name, c), "Nothing was changed: correct it and try again.")) setSaved({ what, before });
  }

  async function undo() {
    if (!saved) return;
    if (await act(() => client.changeWorker(name, saved.before), "The change stays: try Undo again.")) setSaved({ ...saved, undone: true });
  }

  async function askRemove() {
    setError(undefined);
    try {
      setImpact(await client.removeImpact(name));
    } catch (err) {
      setError(`${message(err)}. Nothing was removed: try again.`);
    }
  }

  return (
    <li aria-label={`Machine ${name}`} className="flex min-w-0 flex-col gap-2 rounded-lg border border-line p-3">
      {pick ? (
        <div className="flex flex-wrap items-center gap-2">
          {pick}
          <Header row={row} />
        </div>
      ) : (
        <Header row={row} />
      )}
      <Facts row={row} />
      {extra}
      {error && (
        <p role="alert" className={alertClass}>
          {error}
        </p>
      )}
      {!removed && (
        <Settings row={row} busy={busy} change={(c, what, before) => void change(c, what, before)} />
      )}
      {saved && (
        <div role="status" aria-label={`Last change to ${name}`} className="flex flex-wrap items-center gap-2 rounded-lg bg-bar px-3 py-2 text-sm text-bar-ink">
          <span>{saved.undone ? `Undone: ${saved.what}.` : `Saved: ${saved.what}.`}</span>
          {!saved.undone && (
            <Button variant="bar" disabled={busy} onClick={() => void undo()} title={`Undo: put ${name} back as it was`}>
              Undo
            </Button>
          )}
        </div>
      )}
      <div role="group" aria-label={`Actions for ${name}`} className="flex flex-wrap items-center gap-2">
        <Button
          variant="ghost"
          className={ghost}
          aria-expanded={open}
          aria-controls={`panel-${name}`}
          onClick={() => setOpen((o) => !o)}
          title={`${open ? "Close" : "Open"} ${name}'s panel: its tickets, charts, history and speed`}
        >
          {open ? "Close panel" : "Open panel"}
        </Button>
        {(row.state === "paused" || row.state === "draining") && (
          <Button disabled={busy} onClick={() => void act(() => client.resumeWorker(name), "It stays as it is: try again.")} title={`Resume ${name}: it takes work again`}>
            Resume
          </Button>
        )}
        {/* afm pauses only a working machine: a draining one pauses itself
            once its work is done, or is resumed first. */}
        {!removed && row.state !== "paused" && row.state !== "draining" && (
          <Button
            variant="ghost"
            className={ghost}
            disabled={busy}
            onClick={() => void act(() => client.pauseWorker(name), "It was not paused: try again.")}
            title={`Pause ${name}: it takes no work, and the tickets it builds come back here`}
          >
            Pause
          </Button>
        )}
        {!removed && row.state !== "paused" && row.state !== "draining" && (
          <Button
            variant="ghost"
            className={ghost}
            disabled={busy}
            onClick={() => void act(() => client.drainWorker(name), "It was not drained: try again.")}
            title={`Drain ${name}: it finishes the tickets it builds, takes no new ones, then pauses`}
          >
            Drain
          </Button>
        )}
        {!removed && !impact && (
          <Button variant="ghost" className={ghost} disabled={busy} onClick={() => void askRemove()} title={`Remove ${name}: first see what it affects`}>
            Remove
          </Button>
        )}
      </div>
      {impact && (
        <div role="group" aria-label={`Remove ${name}?`} className="flex flex-col gap-2 rounded-lg border border-line p-3">
          <p className="m-0 text-sm">{impact.says}</p>
          <div className="flex flex-wrap gap-2">
            <Button
              disabled={busy}
              onClick={() => void act(() => client.removeWorker(name), "It was not removed: try again.").then((ok) => ok && setImpact(undefined))}
              title={`Remove ${name} now: this cannot be undone; it joins again only by a new link`}
            >
              Remove {name}
            </Button>
            <Button variant="ghost" className={ghost} onClick={() => setImpact(undefined)} title={`Keep ${name} as it is`}>
              Keep it
            </Button>
          </div>
        </div>
      )}
      {open && <MachinePanel name={name} client={client} tick={tick} />}
    </li>
  );
}

function Header({ row }: { row: WorkerRow }) {
  return (
    <p className="m-0 flex flex-wrap items-center gap-2">
      <span
        role="img"
        aria-label={row.online ? "online now" : "not online"}
        data-testid={`dot-${row.name}`}
        className={`inline-block size-3 rounded-full ${row.online ? "bg-[#16A34A]" : "border border-line bg-card"}`}
      />
      <span className="font-semibold">{row.name}</span>
      <span className="text-sm text-muted">({row.owner || "owner unknown"})</span>
      <span className="rounded-full bg-accent-soft px-2 text-sm" data-testid={`state-${row.name}`}>
        {row.state}
      </span>
    </p>
  );
}

function Facts({ row }: { row: WorkerRow }) {
  const all = row.servers.includes("*");
  return (
    <>
      <p className="m-0 text-sm">
        <span data-testid={`slots-${row.name}`}>
          {row.slots_busy} of {row.slots_allowed} slots in use
        </span>{" "}
        · repos {row.repos_allowed.join(", ") || "none"} · serves{" "}
        <span data-testid={`serves-${row.name}`}>{all ? "every server" : row.servers.join(", ") || "no server, so it takes no work"}</span> · last
        seen {when(row.last_seen)}
      </p>
      <p className="m-0 text-sm">Builds: {row.building.map((t) => t.ticket).join(", ") || "nothing now"}</p>
      <p className="m-0 text-sm" data-testid={`work-${row.name}`}>
        {row.takes_work ? "Getting work" : "Not getting work"}: {row.work}
      </p>
    </>
  );
}

type Change = (c: WorkerAllowance, what: string, before: WorkerAllowance) => void;

// Settings are the machine's allowances, each changed and saved at once.
function Settings({ row, busy, change }: { row: WorkerRow; busy: boolean; change: Change }) {
  const name = row.name;
  const choices = row.server_choices.filter((s) => s !== "*");
  const offeredAll = row.servers_offered.includes("*");
  const all = row.servers.includes("*");
  const serves = (s: string) => all || row.servers.includes(s);
  const toggleServer = (s: string) => {
    const now = all ? choices : row.servers;
    const next = serves(s) ? now.filter((x) => x !== s) : [...now, s];
    change({ servers: next }, `${name} ${serves(s) ? "no longer serves" : "now serves"} ${s}`, { servers: row.servers });
  };
  const toggleRepo = (r: string) => {
    const on = row.repos_allowed.includes(r);
    const next = on ? row.repos_allowed.filter((x) => x !== r) : [...row.repos_allowed, r];
    change({ repos: next }, `${name} ${on ? "no longer builds" : "now builds"} ${r}`, { repos: row.repos_allowed });
  };
  const slots = (n: number) => change({ slots: n }, `${name} may build ${n} ticket${n === 1 ? "" : "s"} at once`, { slots: row.slots_allowed });
  return (
    <div className="flex flex-col gap-2">
      <fieldset className="m-0 flex flex-wrap items-center gap-3 border-0 p-0">
        <legend className="mb-1 text-sm font-semibold">Servers it serves</legend>
        {offeredAll && (
          <Toggle
            label="Every server"
            on={all}
            busy={busy}
            says={`Turn ${all ? "off" : "on"} every server for ${name}`}
            flip={() => change({ servers: all ? [] : ["*"] }, `${name} ${all ? "no longer serves every server" : "now serves every server"}`, { servers: row.servers })}
          />
        )}
        {choices.map((s) => (
          <Toggle key={s} label={s} on={serves(s)} busy={busy || all} says={`Turn ${serves(s) ? "off" : "on"} server ${s} for ${name}`} flip={() => toggleServer(s)} />
        ))}
      </fieldset>
      <div role="group" aria-label={`Slots of ${name}`} className="flex flex-wrap items-center gap-2 text-sm">
        <span className="font-semibold">Slots</span>
        <Button
          variant="ghost"
          className={ghost}
          size="icon"
          aria-label={`One slot fewer for ${name}`}
          title={`${name} builds one ticket fewer at once`}
          disabled={busy || row.slots_allowed <= 0}
          onClick={() => slots(row.slots_allowed - 1)}
        >
          −
        </Button>
        <output aria-label={`Slots allowed to ${name}`} className="min-w-8 text-center">
          {row.slots_allowed}
        </output>
        <Button
          variant="ghost"
          className={ghost}
          size="icon"
          aria-label={`One slot more for ${name}`}
          title={`${name} builds one ticket more at once, up to the ${row.slots_offered} it offered`}
          disabled={busy || row.slots_allowed >= row.slots_offered}
          onClick={() => slots(row.slots_allowed + 1)}
        >
          +
        </Button>
        <span className="text-muted">of {row.slots_offered} offered</span>
      </div>
      <fieldset className="m-0 flex flex-wrap items-center gap-2 border-0 p-0">
        <legend className="mb-1 text-sm font-semibold">Repos it builds</legend>
        {row.repos_offered.map((r) => {
          const on = row.repos_allowed.includes(r);
          return (
            <button
              key={r}
              type="button"
              aria-pressed={on}
              disabled={busy}
              title={`${on ? "Stop" : "Let"} ${name} build ${r}`}
              onClick={() => toggleRepo(r)}
              className={`min-h-10 rounded-full border px-3 text-sm focus-visible:outline-2 focus-visible:outline-accent ${on ? "border-accent bg-accent-soft font-semibold" : "border-line"}`}
            >
              {r}
            </button>
          );
        })}
      </fieldset>
      <Hours row={row} busy={busy} change={change} />
    </div>
  );
}

function Toggle({ label, on, busy, says, flip }: { label: string; on: boolean; busy: boolean; says: string; flip: () => void }) {
  return (
    <label className="flex min-h-10 items-center gap-2 text-sm">
      <input type="checkbox" role="switch" aria-checked={on} checked={on} disabled={busy} onChange={flip} title={says} className="size-5" />
      {label}
    </label>
  );
}

const span = /^(?:(\S+)\s+)?(\d\d:\d\d)-(\d\d:\d\d)$/;
const dayChoices = [
  { value: "", label: "Every day" },
  { value: "Mon-Fri", label: "Mon to Fri" },
  { value: "Sat-Sun", label: "Sat and Sun" },
];

// Hours are when the machine builds, as a range of the day on chosen
// days, or any time; each change is saved at once and must lie within the
// hours it offered, which the server checks.
function Hours({ row, busy, change }: { row: WorkerRow; busy: boolean; change: Change }) {
  const name = row.name;
  const m = span.exec(row.hours_allowed.trim());
  const any = row.hours_allowed.trim() === "";
  const [from, setFrom] = useState(m?.[2] ?? "09:00");
  const [to, setTo] = useState(m?.[3] ?? "18:00");
  const days = m?.[1] ?? "";
  // Only an edited time is saved on blur: passing through by keyboard must
  // not set a range on a machine that builds at any time.
  const edited = useRef(false);
  const saveEdited = () => {
    if (!edited.current) return;
    edited.current = false;
    save(at(days, from, to));
  };
  const save = (h: string) => {
    if (h === row.hours_allowed) return;
    change({ hours: h }, h ? `${name} builds ${h}` : `${name} builds at any time`, { hours: row.hours_allowed });
  };
  const at = (d: string, f: string, t: string) => `${d ? `${d} ` : ""}${f}-${t}`;
  return (
    <fieldset className="m-0 flex flex-wrap items-center gap-2 border-0 p-0 text-sm">
      <legend className="mb-1 font-semibold">Hours it builds</legend>
      <span className="w-full text-muted">
        Offered: {row.hours_offered || "any time"}. Now: {row.hours_allowed || "any time"}.
      </span>
      <Toggle label="Any time" on={any} busy={busy} says={`Let ${name} build at any time it offered`} flip={() => save(any ? at(days, from, to) : "")} />
      {!any && !m && <span>Its hours are several windows; set a range here to replace them.</span>}
      <label className="flex items-center gap-1" title={`The days ${name} builds on`}>
        Days
        <select
          aria-label={`Days ${name} builds`}
          disabled={busy}
          value={days}
          onChange={(e) => save(at(e.target.value, from, to))}
          className="min-h-10 rounded-lg border border-line bg-card px-2"
        >
          {dayChoices.map((d) => (
            <option key={d.value} value={d.value}>
              {d.label}
            </option>
          ))}
        </select>
      </label>
      <label className="flex items-center gap-1" title={`When ${name} starts building each day`}>
        From
        <input
          type="time"
          aria-label={`${name} builds from`}
          disabled={busy}
          value={from}
          onChange={(e) => {
            edited.current = true;
            setFrom(e.target.value);
          }}
          onBlur={saveEdited}
          className="min-h-10 rounded-lg border border-line px-2"
        />
      </label>
      <label className="flex items-center gap-1" title={`When ${name} stops building each day`}>
        to
        <input
          type="time"
          aria-label={`${name} builds until`}
          disabled={busy}
          value={to}
          onChange={(e) => {
            edited.current = true;
            setTo(e.target.value);
          }}
          onBlur={saveEdited}
          className="min-h-10 rounded-lg border border-line px-2"
        />
      </label>
    </fieldset>
  );
}
