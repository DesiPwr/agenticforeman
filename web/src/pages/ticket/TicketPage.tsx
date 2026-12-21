import { useState, type KeyboardEvent } from "react";
import type { ApiClient } from "@/api/client";
import { Card } from "@/components/ui/card";
import { cn } from "@/lib/utils";
import type { TicketRoute } from "@/routes";
import type { Subscribe } from "@/shell/useShell";
import { HeldFor } from "./Decisions";
import { Header } from "./Header";
import { ciChecks, ciRounds, costByRole, facts, findings, timeline } from "./model";
import { NotStarted, PlannedView } from "./Planned";
import { AfterMerge, Cost, Glance } from "./Side";
import { Agents, CIChecksTable, CITable, Findings, Timeline } from "./Tabs";
import { useTicket } from "./useTicket";

const tabs = ["Timeline", "Agents", "CI", "Findings"] as const;
type Tab = (typeof tabs)[number];

// TicketPage is docs/ui/mockup/ticket.dc.html: the ticket's header, its
// timeline, agents, CI rounds and findings, and a side panel of figures.
export function TicketPage({ client, events, route }: { client: ApiClient; events: Subscribe; route: TicketRoute }) {
  const data = useTicket(client, events, route);
  const [tab, setTab] = useState<Tab>("Timeline");
  if (data.error && !data.ticket) {
    return (
      <p role="alert" className="rounded-[14px] border border-[#FED7AA] bg-[#FFEDD5] p-4 text-[#9A3412]">
        {route.key}: {data.error}
      </p>
    );
  }
  const { ticket } = data;
  if (!ticket) return <p className="text-muted">Loading {route.key}…</p>;
  if (ticket.planned) {
    return (
      <>
        <Header client={client} runRef={route.run} ticket={ticket} tracker={data.tracker} run={data.run} />
        <PlannedView planned={ticket.planned} />
        <NotStarted />
      </>
    );
  }
  const after = data.tracker?.after_merge ?? [];
  return (
    <>
      <Header client={client} runRef={route.run} ticket={ticket} tracker={data.tracker} run={data.run} />
      <HeldFor client={client} events={events} ticket={ticket.key} />
      <div className="flex flex-wrap items-start gap-5">
        <Card className="min-w-0 flex-[999_1_560px] overflow-hidden p-0">
          <TabList tab={tab} onTab={setTab} />
          <div role="tabpanel" id={`panel-${tab}`} aria-labelledby={`tab-${tab}`}>
            {tab === "Timeline" && <Timeline steps={timeline({ run: data.run, ticket, events: data.events })} />}
            {tab === "Agents" && <Agents client={client} sessions={data.sessions} tick={data.tick} />}
            {tab === "CI" && (
              <>
                {ticket.ci_waiting && <p className="border-b border-line px-5 py-3 text-sm text-muted">{ticket.ci_waiting}</p>}
                {ticket.draft_wait && (
                  <p className="border-b border-line px-5 py-3 text-sm text-muted">Still a draft: {ticket.draft_wait}</p>
                )}
                <CIChecksTable checks={ciChecks(ticket)} />
                <CITable rounds={ciRounds(ticket, data.events)} />
              </>
            )}
            {tab === "Findings" && <Findings rows={findings(data.events)} />}
          </div>
        </Card>
        <aside className="flex min-w-0 flex-[1_1_280px] flex-col gap-4 lg:max-w-[380px]">
          <Cost cost={costByRole(data.sessions)} />
          <Glance facts={facts({ run: data.run, ticket, events: data.events, peakMemory: data.peakMemory ?? ticket.stack?.memory_bytes, files: data.files })} />
          {after.length > 0 && <AfterMerge steps={after} />}
        </aside>
      </div>
    </>
  );
}

// TabList is a WAI-ARIA tab list: arrow keys move between tabs.
function TabList({ tab, onTab }: { tab: Tab; onTab: (t: Tab) => void }) {
  function onKey(e: KeyboardEvent) {
    const step = e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
    if (!step) return;
    const next = tabs[(tabs.indexOf(tab) + step + tabs.length) % tabs.length] ?? tab;
    onTab(next);
    document.getElementById(`tab-${next}`)?.focus();
  }
  return (
    <div role="tablist" aria-label="Ticket detail" onKeyDown={onKey} className="flex gap-1 overflow-x-auto border-b border-line px-3 pt-2">
      {tabs.map((t) => (
        <button
          key={t}
          id={`tab-${t}`}
          type="button"
          role="tab"
          aria-selected={t === tab}
          aria-controls={`panel-${t}`}
          tabIndex={t === tab ? 0 : -1}
          onClick={() => onTab(t)}
          className={cn(
            "min-h-11 border-b-2 px-3.5 font-medium whitespace-nowrap",
            t === tab ? "border-accent font-semibold text-accent-ink" : "border-transparent text-muted hover:text-ink",
          )}
        >
          {t}
        </button>
      ))}
    </div>
  );
}
