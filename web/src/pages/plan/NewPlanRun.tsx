import { useEffect, useState, type FormEvent } from "react";
import type { ApiClient } from "@/api/client";
import type { PlanMake, Project, ReadyList } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { alertClass, Field, fieldClass, savedClass } from "@/pages/projects/fields";
import { toggled, TicketGroup } from "./TicketGroup";

const errorText = (err: unknown) => (err instanceof Error ? err.message : String(err));

// trackerProject is the tracker project a kept project names, or "" for
// one whose pack has a tracker project per epic.
const trackerProject = (p?: Project) => (typeof p?.options.Project === "string" ? p.options.Project : "");

// pastedKeys reads ticket keys pasted one per line or separated by commas
// or spaces.
const pastedKeys = (text: string) => text.split(/[\s,]+/).filter((k) => k !== "");

// NewPlanRun plans a picked-ticket run from the Plans page: a
// kept project, then the ready tickets of a tracker project, the kept
// project's own to start with, all ticked, and any keys pasted, then Plan.
// The plan waits for a person to approve it, which starts its run.
export function NewPlanRun({ client, onCancel, onPlanned }: { client: ApiClient; onCancel: () => void; onPlanned: () => void }) {
  const [projects, setProjects] = useState<Project[]>();
  const [name, setName] = useState("");
  const [epic, setEpic] = useState("");
  // listed is the tracker project whose ready tickets are asked for, and
  // asked counts the asks, so asking again for the same one reads it again.
  const [listed, setListed] = useState({ epic: "", asked: 0 });
  const [ready, setReady] = useState<ReadyList>();
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [pasted, setPasted] = useState("");
  const [planned, setPlanned] = useState<string[]>();
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);

  function choose(p?: Project) {
    setName(p?.name ?? "");
    setEpic(trackerProject(p));
    setListed((l) => ({ epic: trackerProject(p), asked: l.asked + 1 }));
    setReady(undefined);
    setError(undefined);
  }

  useEffect(() => {
    client.projects().then(
      (ps) => {
        setProjects(ps);
        setName(ps[0]?.name ?? "");
        setEpic(trackerProject(ps[0]));
        setListed((l) => ({ epic: trackerProject(ps[0]), asked: l.asked + 1 }));
      },
      (err: unknown) => {
        setProjects([]);
        setError(errorText(err));
      },
    );
  }, [client]);

  useEffect(() => {
    // A project with no tracker project lists nothing until one is typed.
    if (!name || !listed.epic) return;
    let live = true;
    client.readyTickets(name, listed.epic).then(
      (l) => {
        if (!live) return;
        setReady(l);
        setPicked(new Set(l.ready.map((t) => t.key)));
      },
      (err: unknown) => live && setError(errorText(err)),
    );
    return () => {
      live = false;
    };
  }, [client, name, listed]);

  const ticked = ready?.ready.filter((t) => picked.has(t.key)).map((t) => t.key) ?? [];
  const tickets = [...new Set([...ticked, ...pastedKeys(pasted)])];

  function showReady() {
    setReady(undefined);
    setError(undefined);
    setListed((l) => ({ epic: epic.trim(), asked: l.asked + 1 }));
  }

  async function plan(e: FormEvent) {
    e.preventDefault();
    const o: PlanMake = { Mode: "make", ProjectName: name, Tickets: tickets, Run: { ProjectName: name } };
    if (epic.trim()) o.Project = epic.trim();
    setBusy(true);
    setError(undefined);
    setPlanned(undefined);
    try {
      await client.makePlan(o);
      setPlanned(tickets);
      onPlanned();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Card>
      <form aria-label="New run" onSubmit={plan} className="flex flex-col gap-4">
        <h2 className="m-0 text-[15px] font-semibold">New run</h2>
        {projects?.length === 0 && (
          <p className="m-0 text-muted">
            No projects are kept yet, so there is nothing to plan a run from. <a href="#/setup?section=repos">Add a repo</a>
          </p>
        )}
        {projects && projects.length > 0 && (
          <>
            <Field id="new-plan-project" label="Project" hint="The kept project whose repo and options the run uses">
              {(p) => (
                <select {...p} className={fieldClass} value={name} onChange={(e) => choose(projects.find((pr) => pr.name === e.target.value))}>
                  {projects.map((pr) => (
                    <option key={pr.name} value={pr.name}>
                      {pr.name}
                    </option>
                  ))}
                </select>
              )}
            </Field>
            <Field id="new-plan-epic" label="Tracker project" hint="The tracker project to list ready tickets from; leave it empty to plan only pasted keys">
              {(p) => <input {...p} className={fieldClass} value={epic} onChange={(e) => setEpic(e.target.value)} />}
            </Field>
            <div>
              <Button variant="ghost" onClick={showReady} disabled={!epic.trim()}>
                Show ready tickets
              </Button>
            </div>
          </>
        )}
        {ready && ready.ready.length === 0 && <p className="m-0 text-muted">No tickets are ready in {ready.project}.</p>}
        {ready && ready.ready.length > 0 && (
          <TicketGroup name={ready.project} tickets={ready.ready} picked={picked} onToggle={(k) => setPicked((s) => toggled(s, k))} />
        )}
        {projects && projects.length > 0 && (
          <Field id="new-plan-keys" label="Or paste ticket keys" hint="One per line, or separated by commas; any project the tracker can read">
            {(p) => <textarea {...p} className={`${fieldClass} min-h-16 py-2`} value={pasted} onChange={(e) => setPasted(e.target.value)} />}
          </Field>
        )}
        {error && (
          <p role="alert" className={alertClass}>
            {error}
          </p>
        )}
        {busy && <p className="m-0 text-muted">Planning {tickets.join(", ")}; the architect takes a few minutes.</p>}
        {planned && (
          <p role="status" className={savedClass}>
            Planned {planned.join(", ")}. The plan waits for a person to approve it in the list below.
          </p>
        )}
        <div className="flex flex-wrap gap-2">
          <Button type="submit" disabled={busy || !name || tickets.length === 0}>
            Plan {tickets.length} tickets
          </Button>
          <Button variant="ghost" onClick={onCancel}>
            Cancel
          </Button>
        </div>
      </form>
    </Card>
  );
}
