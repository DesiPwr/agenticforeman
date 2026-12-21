import { useEffect, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { HomeEpic } from "@/api/types";
import type { WorkAgent, WorkEpic, WorkEvent } from "@/api/work";
import { Card } from "@/components/ui/card";
import { epicHref } from "@/routes";
import { useOpenTicket } from "@/shell/TicketPanel";
import { serverName } from "./format";

const time = (at: string) => new Date(at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });

// AgentsNow is each running agent: its role, its ticket and what it is doing.
export function AgentsNow({ agents }: { agents: WorkAgent[] }) {
  const open = useOpenTicket();
  return (
    <Card role="region" aria-label="Agents now" className="flex min-w-0 flex-[1_1_320px] flex-col gap-2">
      <h2 className="m-0 text-base font-semibold">Agents now</h2>
      {agents.length === 0 ? (
        <p className="m-0 text-muted">No agent is running.</p>
      ) : (
        <ul className="m-0 flex list-none flex-col gap-2 p-0 text-sm">
          {agents.map((a) => (
            <li key={`${a.server}/${a.run}/${a.agent}`} className="flex flex-col">
              <span>
                <span className="font-semibold">{a.role}</span>
                {a.ticket && (
                  <>
                    {" on "}
                    <button type="button" className="font-mono underline" onClick={() => open({ key: a.ticket ?? "", run: a.run, server: a.server })}>
                      {a.ticket}
                    </button>
                  </>
                )}
                <span className="text-muted"> · {serverName(a.server)}</span>
              </span>
              <span className="text-muted">{a.doing}</span>
            </li>
          ))}
        </ul>
      )}
    </Card>
  );
}

// Activity is one live feed across runs and servers, newest first.
export function Activity({ events }: { events: WorkEvent[] }) {
  return (
    <Card role="region" aria-label="Activity" className="flex min-w-0 flex-[1_1_420px] flex-col gap-2">
      <h2 className="m-0 text-base font-semibold">Activity</h2>
      {events.length === 0 ? (
        <p className="m-0 text-muted">Nothing has happened yet.</p>
      ) : (
        <ol className="m-0 flex max-h-[420px] list-none flex-col gap-1.5 overflow-y-auto p-0 text-sm">
          {events.map((e, i) => (
            <li key={`${e.server}/${e.run}/${e.at}/${i}`} className="flex flex-wrap gap-x-2">
              <time dateTime={e.at} className="font-mono text-xs text-muted">
                {time(e.at)}
              </time>
              <span className="text-muted">{serverName(e.server)}</span>
              {e.ticket && <span className="font-mono">{e.ticket}</span>}
              <span>
                {e.agent}: {e.text}
              </span>
            </li>
          ))}
        </ol>
      )}
    </Card>
  );
}

// useEpicFacts reads each server's epics as Home listed them: the PRD and
// whether afm follows it, when it last read it and why it stopped.
// A server that does not answer adds none.
function useEpicFacts(client: ApiClient, servers: string): Map<string, HomeEpic> {
  const [facts, setFacts] = useState(new Map<string, HomeEpic>());
  useEffect(() => {
    let live = true;
    const read = servers.split("\n").map(async (s) => {
      try {
        const h = await (s ? client.on(s) : client).home();
        return h.epics.map((e) => [`${s}/${e.epic}`, e] as const);
      } catch {
        return [];
      }
    });
    void Promise.all(read).then((all) => {
      if (live) setFacts(new Map(all.flat()));
    });
    return () => {
      live = false;
    };
  }, [client, servers]);
  return facts;
}

const day = (at: string) => new Date(at).toLocaleString([], { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });

// Following says whether afm follows the epic's PRD, when it last read it,
// and why it stopped when a read failed.
function Following({ e }: { e?: HomeEpic }) {
  if (!e?.followed) return null;
  if (e.stop_reason) return <p className="m-0 text-sm text-[#9A3412]">Following stopped: {e.stop_reason}</p>;
  return <p className="m-0 text-sm text-muted">Following its PRD{e.read_at ? `, last read ${day(e.read_at)}` : ""}</p>;
}

// Epics are each epic's card across servers: stage, PRD, progress, what
// afm does now and next, and Open, which shows the epic's menu beside the
// board.
export function Epics({ client, epics }: { client: ApiClient; epics: WorkEpic[] }) {
  const servers = [...new Set(epics.map((e) => e.server))].sort().join("\n");
  const facts = useEpicFacts(client, servers);
  if (epics.length === 0) return null;
  return (
    <section id="work-epics" aria-label="Epics" className="flex flex-wrap gap-4">
      {epics.map((e) => {
        const f = facts.get(`${e.server}/${e.epic}`);
        return (
        <Card key={`${e.server}/${e.epic}`} role="article" aria-label={`Epic ${e.epic} on ${serverName(e.server)}`} className="flex min-w-[260px] flex-[1_1_300px] flex-col gap-2">
          <div className="flex flex-wrap items-baseline justify-between gap-2">
            <h2 className="m-0 text-base font-semibold">{e.name || e.epic}</h2>
            <span className="rounded-full bg-accent-soft px-2.5 py-0.5 text-xs font-semibold text-accent-ink">{e.stage || "planned"}</span>
          </div>
          <span className="text-xs text-muted">
            {e.epic} · {serverName(e.server)}
            {f?.path && <> · PRD {f.path}</>}
            {f?.latest && <> v{f.latest}</>}
          </span>
          <Following e={f} />
          <div
            role="progressbar"
            aria-label={`Progress of ${e.epic}`}
            aria-valuemin={0}
            aria-valuemax={e.total}
            aria-valuenow={e.done}
            className="h-2 overflow-hidden rounded-full bg-line"
          >
            <div className="h-full bg-accent" style={{ width: `${e.total ? (100 * e.done) / e.total : 0}%` }} />
          </div>
          <span className="text-sm">
            {e.done} of {e.total} done
          </span>
          <p className="m-0 text-sm">
            <span className="font-semibold">Now: </span>
            {e.now.text || "nothing"}
          </p>
          <p className="m-0 text-sm">
            <span className="font-semibold">Next: </span>
            {e.next.text || "nothing"}
          </p>
          <a href={epicHref(e.epic, e.server || undefined)} aria-label={`Open ${e.epic}: build, drafts, history`} className="text-sm">
            Open: build, drafts, history
          </a>
        </Card>
        );
      })}
    </section>
  );
}
