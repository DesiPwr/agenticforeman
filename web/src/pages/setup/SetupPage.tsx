import { useEffect, useMemo, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { SetupItem, SetupReport, SetupState } from "@/api/types";
import { Section } from "@/components/ui/section";
import { cn } from "@/lib/utils";
import { LogsPage } from "@/pages/logs/LogsPage";
import { ProjectPage } from "@/pages/projects/ProjectPage";
import { ReportPage } from "@/pages/report/ReportPage";
import { setupHref, type Route } from "@/routes";
import { SidePanel } from "@/shell/SidePanel";
import type { Subscribe } from "@/shell/useShell";
import { CapacitySection } from "./CapacitySection";
import { Connections } from "./Connections";
import { RemoteResources } from "./RemoteResources";
import { Repos } from "./Repos";
import { Switches } from "./Switches";

const alert = "rounded-[14px] border border-[#FED7AA] bg-[#FFEDD5] p-4 text-[#9A3412]";
const cell = "px-3 py-2.5 align-top";
const message = (err: unknown) => (err instanceof Error ? err.message : String(err));

// A state's words and badge colours, from docs/ui/README.md's states;
// each pair passes 4.5:1.
const states: Record<SetupState, { label: string; badge: string }> = {
  missing: { label: "Missing", badge: "text-[#9A3412] bg-[#FFEDD5]" },
  todo: { label: "To-do", badge: "text-[#854D0E] bg-[#FEF9C3]" },
  done: { label: "Done", badge: "text-[#166534] bg-[#DCFCE7]" },
  fixed: { label: "Fixed", badge: "text-[#1E40AF] bg-[#DBEAFE]" },
  checking: { label: "Checking…", badge: "text-[#374151] bg-[#F3F4F6]" },
};

// What needs the person comes first: missing, then to-dos, then the rest,
// with rows still checking last.
const order: SetupState[] = ["missing", "todo", "done", "fixed", "checking"];

const byState = (items: SetupItem[]) => [...items].sort((a, b) => order.indexOf(a.state) - order.indexOf(b.state));

// SetupPage is everything afm does alone and everything it reaches:
// the switches for what it does without asking, the repos, the
// connections, capacity and servers, the worker machines (Remote
// resources), and the setup checks. section names
// the one to scroll to, and addRepo fills Add a repo.
export function SetupPage({ client, events, route }: { client: ApiClient; events?: Subscribe; route: Route }) {
  const { section, addRepo } = route;
  useEffect(() => {
    if (section) document.getElementById(`setup-${section}`)?.closest("section")?.scrollIntoView?.({ block: "start" });
  }, [section]);
  return (
    <>
      <h1 className="m-0 text-2xl font-bold tracking-tight">Setup</h1>
      <Switches client={client} />
      <Repos key={addRepo ?? ""} client={client} address={addRepo} />
      <Connections client={client} />
      <CapacitySection client={client} />
      <RemoteResources client={client} />
      <Section id="setup-checks" title="Checks">
        <div className="flex flex-col gap-3 px-4.5 py-3.5">
          <Checks client={client} />
        </div>
      </Section>
      <SetupPanels client={client} events={events} route={route} />
    </>
  );
}

// SetupPanels is what Setup opens beside its sections, from its address:
// a repo's project with Try (features 30, 31), a run's morning
// report (28) or its logs (33), on whichever server holds them.
function SetupPanels({ client, route }: { client: ApiClient; events?: Subscribe; route: Route }) {
  const { section, project, run, server } = route;
  const on = useMemo(() => (server ? client.on(server) : client), [client, server]);
  const close = () => {
    window.location.hash = setupHref(section === "repos" ? "repos" : undefined);
  };
  const where = server ? ` on ${server}` : "";
  const of = run ? ` of run ${run}` : ", latest run";
  if (project) {
    return (
      <SidePanel label={`Project ${project}`} onClose={close}>
        <ProjectPage key={project} client={client} name={project} />
      </SidePanel>
    );
  }
  if (section === "reports") {
    return (
      <SidePanel label={`Morning report${of}${where}`} onClose={close}>
        <ReportPage key={`${server ?? ""}/${run ?? "latest"}`} client={on} run={run} />
      </SidePanel>
    );
  }
  if (section === "logs") {
    return (
      <SidePanel label={`Logs${of}${where}`} onClose={close}>
        <LogsPage key={`${server ?? ""}/${run ?? "latest"}`} client={on} run={run} />
      </SidePanel>
    );
  }
  return null;
}

// Checks are this server's setup, as afm setup --check reports it: each
// of afm's needs and its pack's steps, with how to put right what is
// missing. It changes nothing; afm setup at the command line does that.
function Checks({ client }: { client: ApiClient }) {
  const [report, setReport] = useState<SetupReport>();
  const [error, setError] = useState<string>();

  useEffect(() => {
    let live = true;
    // Each row shows as its check ends, so one slow check holds up only its
    // own row.
    const show = (r: SetupReport) => live && setReport(r);
    client.setup(show).then(
      show,
      (err: unknown) => live && setError(message(err)),
    );
    return () => {
      live = false;
    };
  }, [client]);

  return (
    <>
      {error && (
        <p role="alert" className={alert}>
          The setup could not be checked: {error}
        </p>
      )}
      {!report && !error && <p className="text-muted">Checking the setup…</p>}
      {report && <Report report={report} />}
    </>
  );
}

// summary is the report in one line. It says everything is set up only
// when no row is missing, to-do or still checking.
function summary(items: SetupItem[]): string {
  const count = (s: SetupState) => items.filter((i) => i.state === s).length;
  const checking = count("checking");
  if (checking > 0) return `Checking: ${items.length - checking} of ${items.length} finished.`;
  const parts = [];
  if (count("missing") > 0) parts.push(`${count("missing")} missing`);
  if (count("todo") > 0) parts.push(`${count("todo")} to-do`);
  return parts.length === 0 ? "Everything afm checks is set up." : `${parts.join(", ")}.`;
}

function Report({ report }: { report: SetupReport }) {
  const server = report.server ? `server ${report.server}` : "the default server";
  return (
    <>
      <p className="m-0 text-muted">
        What {server} needs{report.pack ? ` with pack ${report.pack}` : ""}. Run afm setup
        {report.server ? ` --server ${report.server}` : ""} at the command line to put it right.
      </p>
      <p role="status" className="m-0 font-semibold">
        {summary(report.items)}
      </p>
      <div className="min-w-0 overflow-hidden rounded-[14px] border border-line bg-card">
        <div className="overflow-x-auto">
          <table aria-label="Setup items" className="w-full min-w-[560px] border-collapse text-sm">
            <thead>
              <tr className="text-left text-xs text-muted">
                <th className={cell}>State</th>
                <th className={cell}>Item</th>
                <th className={cell}>How to fix it</th>
              </tr>
            </thead>
            <tbody>
              {byState(report.items).map((it) => (
                <tr key={it.name} className="border-t border-line">
                  <td className={cell}>
                    <span className={cn("rounded-full px-2.5 py-0.5 text-xs font-semibold whitespace-nowrap", states[it.state].badge)}>
                      {states[it.state].label}
                    </span>
                  </td>
                  <td className={cell}>{it.name}</td>
                  <td className={cn(cell, "text-muted")}>{it.fix}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    </>
  );
}
