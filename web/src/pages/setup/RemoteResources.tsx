import { useCallback, useEffect, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { WorkerRow } from "@/api/fleet";
import type { JoinLink } from "@/api/setup";
import type { MachinePresence, WorkerHistory, WorkerLink, WorkerLinkList, WorkerResources } from "@/api/workers";
import { Button } from "@/components/ui/button";
import { Section } from "@/components/ui/section";
import { alertClass, message } from "./common";
import { allShown, arrange, ListBar, type ListView, PickBox } from "./MachineList";
import { ConductorTimings } from "./MachinePanel";
import { MachineRow } from "./MachineRow";
import { Sparkline } from "./Sparkline";

const when = (iso?: string) => (iso ? new Date(iso).toLocaleString() : "");

// liveEvery is how often the list of machines and their figures are read
// again, so they update without a reload; a worker reports about every 30
// seconds.
const liveEvery = 3000;

// historyHours is how far back a machine's figures panel reads.
const historyHours = 24;

export const gb = (mb: number) => `${(mb / 1024).toFixed(1)} GB`;

// RemoteResources are the worker machines that build for this server:
// the join link a machine joins by, with Copy, Turn off and
// Make new, and the machines that joined, each with the servers it serves
// and Remove; whether this server listens for them and what its
// firewall check found, and each machine's link, the route it uses and
// why, and its afm and pack beside the conductor's; each one's
// current figures, what it can afford now beside what the operator
// approved, why the usual checks hold it, its alerts, and a panel with its
// figures over the last day; and, when it is offline or paused,
// since when, why and where its work went.
//
// Each machine is a row (MachineRow) read from GET /workers/board
// again every few seconds, so the list follows the machines live.
export function RemoteResources({ client, every = liveEvery }: { client: ApiClient; every?: number }) {
  const [link, setLink] = useState<JoinLink>();
  const [machines, setMachines] = useState<WorkerRow[]>();
  const [links, setLinks] = useState<WorkerLinkList>();
  const [presence, setPresence] = useState<MachinePresence[]>([]);
  const [resources, setResources] = useState<WorkerResources[]>();
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [open, setOpen] = useState<string>();
  const [tick, setTick] = useState(0);
  const [view, setView] = useState<ListView>(allShown);
  const [picked, setPicked] = useState<string[]>([]);

  const live = useCallback(() => {
    client.workerBoard().then(
      (rows) => {
        setMachines(rows);
        setTick((t) => t + 1);
      },
      (err: unknown) => setError(`${message(err)}. The list tries again in a few seconds.`),
    );
    client.workerLinks().then(setLinks, (err: unknown) => setError(message(err)));
    client.workerPresence().then(setPresence, (err: unknown) => setError(message(err)));
  }, [client]);
  const read = useCallback(() => {
    client.joinLink().then(setLink, (err: unknown) => setError(message(err)));
    live();
  }, [client, live]);
  useEffect(read, [read]);
  useEffect(() => {
    const t = setInterval(live, every);
    return () => clearInterval(t);
  }, [live, every]);

  useEffect(() => {
    let live = true;
    const readFigures = () =>
      client.workerResources().then(
        (r) => live && setResources(r),
        (err: unknown) => live && setError(message(err)),
      );
    void readFigures();
    const t = setInterval(() => void readFigures(), every);
    return () => {
      live = false;
      clearInterval(t);
    };
  }, [client, every]);

  async function run(what: () => Promise<unknown>) {
    setBusy(true);
    setError(undefined);
    try {
      await what();
      read();
    } catch (err) {
      setError(message(err));
    } finally {
      setBusy(false);
    }
  }

  const joined = machines ?? [];
  // With many machines, the list is counted, sorted, filtered and acted on
  // many at once.
  const shown = arrange(joined, view);
  const linkOf = (name: string) => links?.machines.find((l) => l.machine === name);
  const presenceOf = (name: string) => presence.find((p) => p.machine === name);
  const resourcesOf = (name: string) => resources?.find((r) => r.name === name);
  const isJoined = (name: string) => joined.some((m) => m.name === name);
  // Links and figures of machines not listed as joined, such as one whose
  // record this server has not read yet, still show.
  const otherLinks = links?.machines.filter((l) => !isJoined(l.machine)) ?? [];
  const otherNames = [...new Set([...otherLinks.map((l) => l.machine), ...(resources ?? []).map((r) => r.name).filter((n) => !isJoined(n))])];
  const none = machines !== undefined && resources !== undefined && joined.length === 0 && otherNames.length === 0;
  const details = (name: string) => {
    const res = resourcesOf(name);
    return res ? <Figures w={res} open={open === name} onToggle={() => setOpen(open === name ? undefined : name)} /> : null;
  };
  return (
    <Section id="setup-remote" title="Remote resources">
      <div className="flex flex-col gap-3 px-4.5 py-3.5">
        {error && (
          <p role="alert" className={alertClass}>
            {error}
          </p>
        )}
        {links?.firewall && (
          <p role="alert" className={alertClass}>
            {links.firewall}
          </p>
        )}
        {links?.listening && (
          <p className="m-0 text-sm text-muted">
            Listening for workers at {links.addresses.join(", ")}, key {links.fingerprint}. This conductor runs afm{" "}
            {links.conductor.afm || "(none)"}, pack {links.conductor.pack || "(none)"}.
          </p>
        )}
        {link && <LinkPanel link={link} busy={busy} run={run} client={client} />}
        {none && (
          <>
            <p className="m-0">No machines have joined.</p>
            <p className="m-0 text-sm text-muted">Every ticket builds on this machine.</p>
          </>
        )}
        {joined.length > 0 && (
          <ListBar
            rows={joined}
            shown={shown}
            view={view}
            setView={setView}
            picked={picked}
            setPicked={setPicked}
            client={client}
            onDone={live}
          />
        )}
        {(joined.length > 0 || otherNames.length > 0) && (
          <ul aria-label="Machines" className="m-0 flex list-none flex-col gap-3 p-0">
            {shown.map((m) => {
              const l = linkOf(m.name);
              const p = presenceOf(m.name);
              return (
                <MachineRow
                  key={m.name}
                  row={m}
                  client={client}
                  onChanged={live}
                  tick={tick}
                  pick={<PickBox name={m.name} picked={picked} setPicked={setPicked} />}
                  extra={
                    <>
                      {p && <Presence presence={p} />}
                      {l && <LinkDetails link={l} />}
                      {details(m.name)}
                    </>
                  }
                />
              );
            })}
            {otherNames.map((name) => {
              const l = linkOf(name);
              const p = presenceOf(name);
              const state = l?.state ?? resourcesOf(name)?.state ?? "";
              return (
                <li key={name} aria-label={`Machine ${name}`} className="flex flex-col gap-0.5 rounded-lg border border-line p-3">
                  <p className="m-0 font-semibold">
                    {name} <span className="font-normal text-muted">({state})</span>
                  </p>
                  {p && <Presence presence={p} />}
                  {l && <LinkDetails link={l} />}
                  {details(name)}
                </li>
              );
            })}
          </ul>
        )}
        {open && <WorkerPanel key={open} client={client} name={open} />}
        <ConductorTimings client={client} tick={tick} />
      </div>
    </Section>
  );
}

type Run = (what: () => Promise<unknown>) => Promise<void>;

function LinkPanel({ link, busy, run, client }: { link: JoinLink; busy: boolean; run: Run; client: ApiClient }) {
  const [copied, setCopied] = useState(false);
  const [hours, setHours] = useState(String(link.hours));
  const state = {
    none: "No join link yet.",
    on: `On: one use, until ${when(link.expires_at)}.`,
    off: `Turned off${link.off_by ? ` by ${link.off_by}` : ""}.`,
    used: `Used by ${link.used_by ?? "a machine"} ${when(link.used_at)}.`,
    expired: `Expired ${when(link.expires_at)}.`,
  }[link.state];
  async function copy() {
    await navigator.clipboard?.writeText(link.link);
    setCopied(true);
  }
  return (
    <div role="group" aria-label="Join link" className="flex flex-col gap-2">
      <p className="m-0 font-semibold">Join link</p>
      <p className="m-0 text-sm" data-testid="join-link-state">
        {state} A machine joins with <code>afm worker join &apos;&lt;link&gt;&apos;</code>, and waits for you in Needs you.
      </p>
      {link.state === "on" && (
        <input
          aria-label="Join link text"
          readOnly
          value={link.link}
          className="min-h-10 w-full rounded-lg border border-line bg-card px-3 font-mono text-xs"
          onFocus={(e) => e.currentTarget.select()}
        />
      )}
      <div className="flex flex-wrap items-center gap-2">
        {link.state === "on" && (
          <>
            <Button onClick={() => void copy()} disabled={busy}>
              {copied ? "Copied" : "Copy"}
            </Button>
            <Button variant="ghost" className="border border-line" disabled={busy} onClick={() => void run(() => client.turnOffJoinLink())}>
              Turn off
            </Button>
          </>
        )}
        <Button
          variant={link.state === "on" ? "ghost" : "default"}
          className={link.state === "on" ? "border border-line" : ""}
          disabled={busy}
          onClick={() => void run(() => client.makeJoinLink())}
        >
          Make new
        </Button>
        <label className="flex items-center gap-2 text-sm">
          New links last
          <input
            type="number"
            min={1}
            max={720}
            aria-label="Hours a new link lasts"
            value={hours}
            onChange={(e) => setHours(e.target.value)}
            className="min-h-10 w-20 rounded-lg border border-line px-2"
          />
          hours
        </label>
        <Button
          variant="ghost"
          className="border border-line"
          disabled={busy || Number(hours) === link.hours}
          onClick={() => void run(() => client.setJoinLinkHours(Number(hours)))}
        >
          Save hours
        </Button>
      </div>
      <p className="m-0 text-xs text-muted">Conductor fingerprint {link.fingerprint}. A machine refuses any address that does not prove it.</p>
    </div>
  );
}

// LinkDetails are a machine's link: the route it uses and why,
// and its afm and pack, and whether it takes work.
function LinkDetails({ link }: { link: WorkerLink }) {
  return (
    <>
      {link.route ? (
        <>
          <p className="m-0 text-sm">
            Route: {link.route} {link.kind === "this machine" ? "on this machine" : `over the ${link.kind}`}
          </p>
          <p className="m-0 text-sm text-muted">Why: {link.why}</p>
        </>
      ) : (
        <p className="m-0 text-sm">No route yet: it has not connected over the link.</p>
      )}
      <p className="m-0 text-sm">
        afm {link.afm_version || "(none)"}, pack {link.pack_version || "(none)"}:{" "}
        {link.work ? "Takes work" : `No work: ${link.needs ?? ""}`}
      </p>
    </>
  );
}

// Presence says since when a machine is offline or paused and why, and
// where each ticket taken back from it builds now. An online machine shows
// nothing more than its state.
function Presence({ presence }: { presence: MachinePresence }) {
  if (presence.state !== "offline" && presence.state !== "paused") {
    return null;
  }
  const state = presence.state === "offline" ? "Offline" : "Paused";
  return (
    <>
      <p className="m-0 text-sm">
        {state} since {sinceWhen(presence.since)}: {presence.why}
      </p>
      {presence.work.map((w) => (
        <p key={`${w.run}:${w.ticket}`} className="m-0 text-sm text-muted">
          {w.to ? `${w.ticket} moved to the ${w.to === "conductor" ? "conductor" : `machine ${w.to}`}` : `${w.ticket} waits to be placed again`}
        </p>
      ))}
    </>
  );
}

// sinceWhen is a time as the operator reads it, or "an unknown time".
function sinceWhen(at: string): string {
  const t = new Date(at);
  return Number.isNaN(t.getTime()) ? "an unknown time" : t.toLocaleString();
}

// Figures are a machine's current figures: approved beside what
// it can afford now, its latest report, why the usual checks hold it, its
// alerts, and the button that opens its panel.
function Figures({ w, open, onToggle }: { w: WorkerResources; open: boolean; onToggle: () => void }) {
  const r = w.latest;
  return (
    <div className="text-sm">
      <div className="flex flex-wrap items-baseline gap-x-3">
        <span>
          approved {w.approved}, can afford {w.affordable} now
        </span>
        <button type="button" className="ml-auto text-link" aria-expanded={open} onClick={onToggle}>
          {open ? `Hide ${w.name}'s figures` : `Show ${w.name}'s figures`}
        </button>
      </div>
      {r ? (
        <p className="m-0 mt-1">
          Memory {gb(r.memory_free_mb)} free of {gb(r.memory_total_mb)}; {r.cpu_idle >= 0 ? `CPU ${r.cpu_idle.toFixed(0)}% idle, ` : ""}
          load {r.load.toFixed(1)} on {r.cpus} CPUs; {gb(r.disk_free_mb)} disk free;{" "}
          {r.docker_limit_mb > 0 ? `Docker ${gb(r.docker_used_mb)} of ${gb(r.docker_limit_mb)}; ` : ""}
          {powerText(r.power, r.battery_percent)}; plan usage {(r.usage * 100).toFixed(0)}%; {r.slots_busy} busy; {r.round_trip_ms} ms away.
        </p>
      ) : (
        <p className="m-0 mt-1 text-muted">No figures yet.</p>
      )}
      {w.held && <p className="m-0 mt-1">Gets no work now: {w.held}</p>}
      {w.alerts.length > 0 && (
        <ul aria-label={`${w.name}'s alerts`} className="m-0 mt-1 list-none p-0">
          {w.alerts.map((a) => (
            <li key={a.figure} className={alertClass}>
              {a.text}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function powerText(power: string, battery: number): string {
  switch (power) {
    case "mains":
      return "on mains";
    case "battery":
      return battery >= 0 ? `on battery (${battery}%)` : "on battery";
  }
  return "power unknown";
}

// WorkerPanel is one machine's figures over the last day, one small chart
// per figure, each agent's and stack's share now, and the same figures as
// a table.
function WorkerPanel({ client, name }: { client: ApiClient; name: string }) {
  const [h, setH] = useState<WorkerHistory>();
  const [error, setError] = useState<string>();
  useEffect(() => {
    client.workerHistory(name, historyHours).then(setH, (err: unknown) => setError(message(err)));
  }, [client, name]);
  const title = `${name}'s figures`;
  return (
    <section aria-label={title} className="rounded-lg border border-border p-3">
      <h3 className="m-0 mb-2 text-sm font-semibold">
        {title}, last {historyHours} hours
      </h3>
      {error && (
        <p role="alert" className={alertClass}>
          {error}
        </p>
      )}
      {h && <PanelBody h={h} />}
    </section>
  );
}

function PanelBody({ h }: { h: WorkerHistory }) {
  const span = `over the last ${historyHours} hours`;
  const latest = h.extras.at(-1);
  const charts = [
    { name: "Free memory", unit: "GB", points: h.figures.map((f) => ({ at: f.at, value: f.memory_free_mb / 1024 })) },
    { name: "Load average", unit: "", points: h.figures.map((f) => ({ at: f.at, value: f.load })) },
    { name: "Free disk", unit: "GB", points: h.figures.map((f) => ({ at: f.at, value: f.disk_free_mb / 1024 })) },
    { name: "Docker memory used", unit: "GB", points: h.extras.map((r) => ({ at: r.at, value: r.docker_used_mb / 1024 })) },
    { name: "Plan usage", unit: "%", points: h.figures.map((f) => ({ at: f.at, value: f.usage * 100 })) },
  ];
  return (
    <div className="flex flex-col gap-3">
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
        {charts.map((c) => (
          <Sparkline key={c.name} label={`${c.name} ${span}`} title={c.name} unit={c.unit} points={c.points} />
        ))}
      </div>
      {latest && (
        <table aria-label="Shares" className="w-full text-left text-sm">
          <caption className="text-left font-semibold">Each agent's and stack's share now</caption>
          <thead>
            <tr>
              <th>Agent or stack</th>
              <th>CPU</th>
              <th>Memory</th>
            </tr>
          </thead>
          <tbody>
            {[...latest.agents.map((s) => ({ ...s, kind: "agent" })), ...latest.stacks.map((s) => ({ ...s, kind: "stack" }))].map((s) => (
              <tr key={`${s.kind}:${s.name}`}>
                <td>
                  {s.name} ({s.kind})
                </td>
                <td>{s.cpu_percent.toFixed(0)}%</td>
                <td>{gb(s.memory_mb)}</td>
              </tr>
            ))}
            <tr>
              <td>the owner's own work</td>
              <td>{latest.owner_cpu_percent.toFixed(0)}%</td>
              <td />
            </tr>
          </tbody>
        </table>
      )}
      <details>
        <summary className="cursor-pointer text-sm">Figures as a table</summary>
        <table aria-label="Figures over time" className="w-full text-left text-sm">
          <thead>
            <tr>
              <th>At</th>
              <th>Free memory</th>
              <th>Load</th>
              <th>Free disk</th>
              <th>Plan usage</th>
              <th>Busy</th>
            </tr>
          </thead>
          <tbody>
            {h.figures.map((f) => (
              <tr key={f.at}>
                <td>{new Date(f.at).toLocaleString()}</td>
                <td>{gb(f.memory_free_mb)}</td>
                <td>{f.load.toFixed(1)}</td>
                <td>{gb(f.disk_free_mb)}</td>
                <td>{(f.usage * 100).toFixed(0)}%</td>
                <td>{f.slots_busy}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </details>
    </div>
  );
}
