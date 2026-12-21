import { useCallback, useEffect, useMemo, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { RunSummary } from "@/api/types";
import { Section } from "@/components/ui/section";
import { DecisionsPage } from "@/pages/decisions/DecisionsPage";
import { EpicPage } from "@/pages/intake/EpicPage";
import { ResourcesPage } from "@/pages/resources/ResourcesPage";
import { decisionsHref, workHref, type Route } from "@/routes";
import { SidePanel } from "@/shell/SidePanel";
import type { Subscribe } from "@/shell/useShell";

// WorkPanels is what Work opens beside the board, from its address:
// an epic with its menu (Build, decisions and version history,
// features 8, 13 and 18), or the picked run's architect decisions or
// resources (features 7 and 29), on whichever server holds them.
export function WorkPanels({ client, events, route }: { client: ApiClient; events: Subscribe; route: Route }) {
  const { server, run, epic, view } = route;
  const on = useMemo(() => (server ? client.on(server) : client), [client, server]);
  const stream = useCallback<Subscribe>((o) => events({ ...o, ...(server ? { server } : {}) }), [events, server]);
  const close = () => {
    window.location.hash = workHref({ run, server });
  };
  const where = server ? ` on ${server}` : "";
  if (epic) {
    return (
      <SidePanel label={`Epic ${epic}${where}`} onClose={() => (window.location.hash = workHref())}>
        <EpicPage key={`${server ?? ""}/${epic}`} client={on} events={stream} epicKey={epic} />
        <EpicRuns client={on} epic={epic} server={server} />
      </SidePanel>
    );
  }
  if (view === "decisions") {
    return (
      <SidePanel label={`Decisions${run ? ` of run ${run}` : ""}${where}`} onClose={close}>
        <DecisionsPage key={`${server ?? ""}/${run ?? "latest"}`} client={on} run={run} />
      </SidePanel>
    );
  }
  if (view === "resources") {
    return (
      <SidePanel label={`Resources${run ? ` of run ${run}` : ""}${where}`} onClose={close}>
        <ResourcesPage key={`${server ?? ""}/${run ?? "latest"}`} client={on} subscribe={stream} run={run} />
      </SidePanel>
    );
  }
  return null;
}

// EpicRuns is the epic's history of runs, each with what the architect
// decided in it and who answered what (feature 8).
function EpicRuns({ client, epic, server }: { client: ApiClient; epic: string; server?: string }) {
  const [runs, setRuns] = useState<RunSummary[]>();
  useEffect(() => {
    client.runs().then(
      (all) => setRuns(all.filter((s) => s.run.epic === epic)),
      () => setRuns([]),
    );
  }, [client, epic]);
  if (!runs || runs.length === 0) return null;
  return (
    <Section id="epic-runs" title="Runs and their decisions">
      <ul aria-label={`Runs of ${epic}`} className="m-0 flex list-none flex-col gap-1 px-4.5 py-3.5 text-sm">
        {runs.map(({ run, tickets, merged }) => (
          <li key={run.id} className="flex flex-wrap gap-x-3">
            <a href={workHref({ run: run.id, server })}>Run {run.id}</a>
            <span className="text-muted">
              {run.state} · {merged} of {tickets} merged
            </span>
            <a href={decisionsHref(run.id, server)}>Its decisions</a>
          </li>
        ))}
      </ul>
    </Section>
  );
}
