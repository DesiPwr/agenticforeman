import { useCallback, useEffect, useMemo, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { Report } from "@/api/types";
import type { Work, WorkRun } from "@/api/work";
import { RunHeader } from "@/board/RunHeader";
import { RunPerformance } from "@/board/RunPerformance";
import { RunTotals } from "@/board/RunTotals";
import { steadyPoll } from "@/lib/poll";
import { runHref, type Route } from "@/routes";
import type { Subscribe } from "@/shell/useShell";
import { Board } from "./Board";
import { Activity, AgentsNow, Epics } from "./Feeds";
import { runKey, serverName } from "./format";
import { Gauges } from "./Gauges";
import { WorkPanels } from "./Panels";

const alert = "m-0 rounded-[14px] border border-[#FED7AA] bg-[#FFEDD5] p-4 text-[#9A3412]";

// workPoll is how often the screen reads Work again with no event to
// prompt it: other servers' changes reach it only so. A slower answer
// stretches it (steadyPoll).
export const workPoll = 5_000;

const message = (err: unknown) => (err instanceof Error ? err.message : String(err));

// useWork reads Work, again on every change this server streams and every
// workPoll for the other servers, one read at a time.
function useWork(client: ApiClient, events: Subscribe) {
  const [work, setWork] = useState<Work>();
  const [error, setError] = useState<string>();
  const read = useCallback(
    () =>
      client.work().then(
        (w) => {
          setWork(w);
          setError(undefined);
        },
        (err: unknown) => setError(message(err)),
      ),
    [client],
  );
  useEffect(() => {
    const poll = steadyPoll(read, workPoll);
    const stop = events({ home: true, onEvent: poll.nudge });
    return () => {
      poll.stop();
      stop();
    };
  }, [read, events]);
  return { work, error, read };
}

// WorkPage is the Work screen: what is happening on every server and where
// each ticket's time goes. The run filter, which the address keeps
// (#/work?run=<id>), narrows it to one run, whose menu, totals and
// performance it shows. A ticket, an epic, or a run's decisions or
// resources open in the side panel.
export function WorkPage({ client, events, route = { page: { slug: "work", label: "Work" } } }: { client: ApiClient; events: Subscribe; route?: Route }) {
  const { work, error, read } = useWork(client, events);
  const picked = route.run ? runKey(route.server ?? "", route.run) : "";
  const run = work?.runs.find((r) => runKey(r.server, r.id) === picked);
  const inRun = <T extends { server: string; run: number }>(xs: T[]) => (run ? xs.filter((x) => x.server === run.server && x.run === run.id) : xs);
  useEffect(() => {
    if (route.view === "epics" && work) document.getElementById("work-epics")?.scrollIntoView?.({ block: "start" });
  }, [route.view, work]);
  return (
    <>
      <h1 className="m-0 text-2xl font-bold tracking-tight">Work</h1>
      {error && (
        <p role="alert" className={alert}>
          Work could not be read: {error}
        </p>
      )}
      {!work && !error && <p className="text-muted">Loading…</p>}
      {work && (
        <>
          <Gauges servers={work.servers} />
          <RunFilter runs={work.runs} picked={picked} />
          {route.run && !run && <p className="m-0 text-muted">Run {route.run} is not among the runs Work lists now.</p>}
          {run && <RunCard key={picked} client={client} run={run} onChanged={() => void read()} />}
          <Board tickets={inRun(work.tickets)} />
          <div className="flex flex-wrap items-start gap-5">
            <AgentsNow agents={inRun(work.agents)} />
            <Activity events={inRun(work.activity)} />
          </div>
          <Epics client={client} epics={run ? work.epics.filter((e) => e.server === run.server && e.runs.includes(run.id)) : work.epics} />
        </>
      )}
      <WorkPanels client={client} events={events} route={route} />
    </>
  );
}

// RunFilter picks a run by moving the address, so a run's link lands on it.
function RunFilter({ runs, picked }: { runs: WorkRun[]; picked: string }) {
  const pick = (k: string) => {
    const r = runs.find((x) => runKey(x.server, x.id) === k);
    window.location.hash = r ? runHref(r.id, r.server || undefined) : "#/work";
  };
  return (
    <label className="flex flex-wrap items-center gap-2 text-sm">
      <span className="font-semibold">Run</span>
      <select value={picked} onChange={(e) => pick(e.target.value)} className="min-h-10 rounded-lg border border-line bg-card px-3">
        <option value="">All runs</option>
        {runs.map((r) => (
          <option key={runKey(r.server, r.id)} value={runKey(r.server, r.id)}>
            {serverName(r.server)} · run {r.id} · {r.epic} ({r.state})
          </option>
        ))}
      </select>
    </label>
  );
}

// RunCard is the picked run (features 21, 22): its menu with Stop and
// Continue, its totals and its performance, read from the server that
// holds it.
function RunCard({ client, run, onChanged }: { client: ApiClient; run: WorkRun; onChanged: () => void }) {
  const [report, setReport] = useState<Report>();
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState<"stop" | "continue">();
  const on = useMemo(() => (run.server ? client.on(run.server) : client), [client, run.server]);
  const load = useCallback(() => {
    on.report(run.id).then(setReport, (err: unknown) => setError(message(err)));
  }, [on, run.id]);
  useEffect(load, [load]);
  function call(what: "stop" | "continue") {
    setBusy(what);
    setError(undefined);
    (what === "stop" ? on.stopRun(run.id) : on.continueRun(run.id))
      .then(() => {
        load();
        onChanged();
      }, (err: unknown) => setError(message(err)))
      .finally(() => setBusy(undefined));
  }
  const shown = report?.run ?? { id: run.id, epic: run.epic, state: run.state };
  return (
    <>
      <RunHeader
        run={shown}
        server={run.server}
        waiting={report?.waiting}
        onStop={() => call("stop")}
        stopping={busy === "stop"}
        onContinue={() => call("continue")}
        continuing={busy === "continue"}
      />
      {error && (
        <p role="alert" className={alert}>
          {error}
        </p>
      )}
      {report?.run && <RunTotals report={report} />}
      {report?.performance && <RunPerformance perf={report.performance} />}
    </>
  );
}
