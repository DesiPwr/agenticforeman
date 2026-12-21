import { useEffect, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { LogLine, LogQuery, Run } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { cn } from "@/lib/utils";
import { RunPicker } from "@/pages/RunPicker";
import { logsHref, ticketHref } from "@/routes";

const alert = "rounded-[14px] border border-[#FED7AA] bg-[#FFEDD5] p-4 text-[#9A3412]";
const cell = "px-3 py-2.5 align-top";
const message = (err: unknown) => (err instanceof Error ? err.message : String(err));

// The level filter keeps that level and louder, as the server does.
const levelChoices = [
  { value: "", label: "Every level" },
  { value: "INFO", label: "Info and louder" },
  { value: "WARN", label: "Warnings and errors" },
  { value: "ERROR", label: "Errors only" },
];

// A level's badge colours from docs/ui/README.md's states; each pair
// passes 4.5:1.
const badges: Record<string, string> = {
  ERROR: "text-[#9A3412] bg-[#FFEDD5]",
  WARN: "text-[#854D0E] bg-[#FEF9C3]",
  INFO: "text-[#1E40AF] bg-[#DBEAFE]",
};

// logQuery names only the filters set, so an unfiltered first page asks
// for the plain log.
function logQuery(level: string, ticket: string, after?: number): LogQuery {
  const q: LogQuery = {};
  if (after) q.after = after;
  if (level) q.level = level;
  if (ticket) q.ticket = ticket;
  return q;
}

interface Shown {
  lines: LogLine[];
  next: number;
  more: boolean;
}

// LogsPage is the server's log lines about a run, filtered by level and
// ticket on the server, so each page is full, and paged with Load more.
export function LogsPage({ client, run }: { client: ApiClient; run?: number }) {
  const ref = run ?? "latest";
  const [level, setLevel] = useState("");
  const [ticket, setTicket] = useState("");
  const [shown, setShown] = useState<Shown>();
  const [error, setError] = useState<string>();
  const [loading, setLoading] = useState(false);
  const [header, setHeader] = useState<Run>();
  const [tickets, setTickets] = useState<string[]>([]);

  // The report names the run and its tickets, for the heading and the
  // ticket filter; without it the log still reads.
  useEffect(() => {
    client.report(ref).then(
      (r) => {
        setHeader(r.run);
        setTickets(r.lines.map((l) => l.ticket));
      },
      () => setTickets([]),
    );
  }, [client, ref]);

  useEffect(() => {
    let live = true;
    client.runLog(ref, logQuery(level, ticket)).then(
      (p) => live && setShown({ lines: p.lines, next: p.next, more: p.more }),
      (err: unknown) => live && setError(message(err)),
    );
    return () => {
      live = false;
    };
  }, [client, ref, level, ticket]);

  // filter starts the log again from its first page under a new filter.
  const filter = (set: (v: string) => void) => (v: string) => {
    setShown(undefined);
    setError(undefined);
    set(v);
  };

  async function more() {
    if (!shown) return;
    setLoading(true);
    try {
      const p = await client.runLog(ref, logQuery(level, ticket, shown.next));
      setShown({ lines: [...shown.lines, ...p.lines], next: p.next, more: p.more });
    } catch (err) {
      setError(message(err));
    } finally {
      setLoading(false);
    }
  }

  return (
    <>
      <h1 className="m-0 text-2xl font-bold tracking-tight">{header ? `Logs · Run ${header.id} · ${header.epic}` : "Logs"}</h1>
      <div className="flex flex-wrap items-end gap-3">
        <RunPicker client={client} id="logs" run={run} hrefOf={(r) => logsHref(r)} />
        <Select id="logs-level" label="Level" value={level} onChange={(e) => filter(setLevel)(e.target.value)}>
          {levelChoices.map((c) => (
            <option key={c.value} value={c.value}>
              {c.label}
            </option>
          ))}
        </Select>
        <Select id="logs-ticket" label="Ticket" value={ticket} onChange={(e) => filter(setTicket)(e.target.value)}>
          <option value="">Every ticket</option>
          {tickets.map((t) => (
            <option key={t} value={t}>
              {t}
            </option>
          ))}
        </Select>
      </div>
      {error && (
        <p role="alert" className={alert}>
          The log could not be read: {error}
        </p>
      )}
      {!shown && !error && <p className="text-muted">Loading the log…</p>}
      {shown && <Lines lines={shown.lines} run={header?.id ?? run} />}
      {shown?.more && (
        <div>
          <Button variant="ghost" className="border border-line" disabled={loading} onClick={() => void more()}>
            Load more
          </Button>
        </div>
      )}
    </>
  );
}

const clock = new Intl.DateTimeFormat("en-GB", { hour: "2-digit", minute: "2-digit", second: "2-digit" });

function Lines({ lines, run }: { lines: LogLine[]; run?: number }) {
  return (
    <div className="min-w-0 overflow-hidden rounded-[14px] border border-line bg-card">
      {lines.length === 0 ? (
        <p className="m-0 px-4.5 py-3.5 text-muted">No log lines match.</p>
      ) : (
        <div className="overflow-x-auto">
          <table aria-label="Log lines" className="w-full min-w-[640px] border-collapse text-sm">
            <thead>
              <tr className="text-left text-xs text-muted">
                <th className={cell}>Time</th>
                <th className={cell}>Level</th>
                <th className={cell}>Message</th>
                <th className={cell}>Ticket</th>
                <th className={cell}>Details</th>
              </tr>
            </thead>
            <tbody>
              {lines.map((l) => (
                <Line key={l.id} line={l} run={run} />
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}

function Line({ line: l, run }: { line: LogLine; run?: number }) {
  const { ticket, ...rest } = l.attrs ?? {};
  const details = Object.keys(rest)
    .sort()
    .map((k) => `${k}=${rest[k]}`)
    .join(" ");
  return (
    <tr className="border-t border-line">
      <td className={cn(cell, "font-mono whitespace-nowrap text-muted")}>{clock.format(new Date(l.time))}</td>
      <td className={cell}>
        <span className={cn("rounded-full px-2.5 py-0.5 text-xs font-semibold", badges[l.level] ?? "text-[#374151] bg-[#F3F4F6]")}>{l.level}</span>
      </td>
      <td className={cell}>{l.message}</td>
      <td className={cell}>
        {ticket && (
          <a href={ticketHref(ticket, run)} className="font-mono font-medium">
            {ticket}
          </a>
        )}
      </td>
      <td className={cn(cell, "font-mono text-xs break-all text-muted")}>{details}</td>
    </tr>
  );
}
