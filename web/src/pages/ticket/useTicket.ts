import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, type ApiClient } from "@/api/client";
import type { AfmEvent, AgentSession, Run, Ticket, TrackerTicket } from "@/api/types";
import type { TicketRoute } from "@/routes";
import type { Subscribe } from "@/shell/useShell";
import { filesChanged, ticketEvents } from "./model";

export interface TicketData {
  ticket?: Ticket;
  tracker?: TrackerTicket;
  run?: Run;
  sessions: AgentSession[];
  events: AfmEvent[];
  peakMemory?: number;
  files?: number;
  error?: string;
  // tick counts the ticket's agent events, so an open output view knows
  // when to read on.
  tick: number;
}

const message = (err: unknown) => (err instanceof Error ? err.message : String(err));

// useTicket loads one ticket's page from afm's API and keeps it live from
// the run's event stream: each of the ticket's events joins the timeline
// and reloads the ticket and its agents.
export function useTicket(client: ApiClient, subscribe: Subscribe, route: TicketRoute): TicketData {
  const { key, run } = route;
  const [data, setData] = useState<TicketData>({ sessions: [], events: [], tick: 0 });
  const busy = useRef(false);
  const again = useRef(false);

  // reload reads the ticket and its sessions again. Events come in bursts,
  // so a reload asked for while one runs makes one more, not one each.
  const reload = useCallback(async () => {
    if (busy.current) {
      again.current = true;
      return;
    }
    busy.current = true;
    try {
      do {
        again.current = false;
        const [ticket, sessions] = await Promise.all([client.ticket(key, run), client.ticketAgents(key, run)]);
        setData((d) => ({ ...d, ticket, sessions, error: undefined }));
      } while (again.current);
    } catch (err) {
      // A signed-out browser is the shell's to say.
      setData((d) => ({ ...d, error: err instanceof ApiError && err.status === 401 ? undefined : message(err) }));
    } finally {
      busy.current = false;
    }
  }, [client, key, run]);

  useEffect(() => {
    setData({ sessions: [], events: [], tick: 0 });
    void reload();
    client.ticketTracker(key, run).then(
      (tracker) => setData((d) => ({ ...d, tracker })),
      (err: unknown) => setData((d) => ({ ...d, tracker: { key, reason: message(err) } })),
    );
    client.runStatus(run).then(
      (s) => setData((d) => ({ ...d, run: s.run })),
      () => {},
    );
    client.runResources(run).then(
      (r) => setData((d) => ({ ...d, peakMemory: r.tickets.find((t) => t.ticket === key)?.peak_memory_bytes })),
      () => {},
    );
    return subscribe({
      run,
      onEvent: (e) => {
        if (ticketEvents([e], key).length === 0) return;
        const agent = e.kind.startsWith("agent_");
        setData((d) => (d.events.some((x) => x.id === e.id) ? d : { ...d, events: [...d.events, e], tick: d.tick + (agent ? 1 : 0) }));
        // Each line an agent writes changes nothing but its output; a turn's
        // end changes its turns and cost.
        if (!agent || e.kind === "agent_turn_end") void reload();
      },
    });
  }, [client, subscribe, key, run, reload]);

  useFiles(client, data.sessions, setData);
  return data;
}

// useFiles counts the files the ticket's builders edited, read again only
// when a builder takes another turn.
function useFiles(client: ApiClient, sessions: AgentSession[], setData: (f: (d: TicketData) => TicketData) => void) {
  const builders = sessions.filter((s) => s.role === "builder");
  const turns = builders.map((s) => `${s.session}:${s.turns}`).join(",");
  useEffect(() => {
    if (!turns) return;
    let live = true;
    const ids = turns.split(",").map((t) => t.split(":")[0] ?? "");
    Promise.all(ids.map((id) => allOutput(client, id)))
      .then((outs) => {
        if (live) setData((d) => ({ ...d, files: filesChanged(outs.flat()).length || undefined }));
      })
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [client, turns, setData]);
}

async function allOutput(client: ApiClient, session: string) {
  const items = [];
  let after = 0;
  for (;;) {
    const page = await client.agentOutput(session, after);
    items.push(...page.items);
    if (!page.more || page.next === after) return items;
    after = page.next;
  }
}
