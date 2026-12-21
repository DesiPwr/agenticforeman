import { useEffect, useMemo, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { Draft, Project, Run } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Section } from "@/components/ui/section";
import { cn } from "@/lib/utils";
import { coversRepos, groupByRepo, matchesRepo } from "@/pages/plan/picker";
import { toggled, TicketGroup } from "@/pages/plan/TicketGroup";
import { Field, fieldClass } from "@/pages/projects/fields";
import { newProjectHref, planHref } from "@/routes";
import { message } from "./model";

const ok = "rounded-[14px] border border-[#BBF7D0] bg-[#DCFCE7] p-4 text-[#166534]";
const alert = "rounded-[14px] border border-[#FED7AA] bg-[#FFEDD5] p-4 text-[#9A3412]";

// Started is a run planning one or more repos' picked tickets.
interface Started {
  repos: string[];
  run: Run;
  tickets: string[];
}

// A plan is one run to start: the project it runs from and its tickets.
interface Plan {
  repos: string[];
  project: string;
  tickets: string[];
}

// PlanTickets plans an intake's created tickets by the repo each was
// drafted for. When a kept project holds every one of the repos, one
// picked-ticket run of it plans them all; otherwise each repo
// is one run, from a kept project of that repo. The epic is each run's
// tracker project. Each run plans first and waits for a person to approve
// the plan. A repo no kept project has starts nothing; the server refuses
// one planned into another repo.
export function PlanTickets({ client, epic, drafts }: { client: ApiClient; epic: string; drafts: Draft[] }) {
  const groups = useMemo(() => groupByRepo(drafts), [drafts]);
  const [projects, setProjects] = useState<Project[]>();
  const [chosen, setChosen] = useState<Record<string, string>>({});
  const [chosenAll, setChosenAll] = useState<string>();
  const [picked, setPicked] = useState<Record<string, Set<string>>>({});
  const [started, setStarted] = useState<Started[]>([]);
  const [errors, setErrors] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    client.projects().then(setProjects, (err: unknown) => {
      setProjects([]);
      setErrors([message(err)]);
    });
  }, [client]);

  const repos = groups.map((g) => g.repo);
  const covering = (projects ?? []).filter((p) => coversRepos(p, repos));
  const allProject = covering.length > 0 ? (chosenAll ?? covering[0]?.name) : undefined;
  const matching = (repo: string) => (projects ?? []).filter((p) => matchesRepo(p, repo));
  const pickedOf = (repo: string) => picked[repo] ?? new Set(groups.find((g) => g.repo === repo)?.tickets.map((t) => t.key));
  const projectOf = (repo: string) => chosen[repo] ?? matching(repo)[0]?.name;
  const ticked = (repo: string) =>
    groups
      .find((g) => g.repo === repo)
      ?.tickets.map((t) => t.key)
      .filter((k) => pickedOf(repo).has(k)) ?? [];
  const plans: Plan[] = allProject
    ? [{ repos, project: allProject, tickets: repos.flatMap(ticked) }].filter((p) => p.tickets.length > 0)
    : groups.flatMap((g) => {
        const project = projectOf(g.repo);
        const tickets = ticked(g.repo);
        return project && tickets.length > 0 ? [{ repos: [g.repo], project, tickets }] : [];
      });
  const count = plans.reduce((n, p) => n + p.tickets.length, 0);

  async function plan() {
    setBusy(true);
    setErrors([]);
    const runs: Started[] = [];
    const failed: string[] = [];
    // One at a time, so the runs are numbered in the order shown.
    for (const p of plans) {
      try {
        runs.push({ repos: p.repos, run: await client.startRun({ ProjectName: p.project, Project: epic, Tickets: p.tickets }), tickets: p.tickets });
      } catch (err) {
        failed.push(`${p.repos.join(", ")}: ${message(err)}`);
      }
    }
    setStarted(runs);
    setErrors(failed);
    setBusy(false);
  }

  return (
    <Section id="intake-plan" title="Plan the tickets">
      <div className="flex flex-col gap-3 px-4.5 py-3.5">
        <p className="m-0 text-[13px] text-muted">
          {allProject
            ? "Every repo's ticked tickets are planned as one run, from a kept project that holds all the repos."
            : "Each repo's ticked tickets are planned as one run, from a kept project of that repo."}
        </p>
        {allProject && (
          <Field id="intake-plan-project-all" label="Project for every repo" hint="The kept project holding all these repos, whose options the run uses">
            {(p) => (
              <select {...p} className={fieldClass} value={allProject} onChange={(e) => setChosenAll(e.target.value)}>
                {covering.map((pr) => (
                  <option key={pr.name} value={pr.name}>
                    {pr.name}
                  </option>
                ))}
              </select>
            )}
          </Field>
        )}
        {projects &&
          groups.map((g, i) => {
            const offer = matching(g.repo);
            return (
              <TicketGroup
                key={g.repo}
                name={g.repo}
                tickets={g.tickets}
                picked={pickedOf(g.repo)}
                onToggle={(k) => setPicked((all) => ({ ...all, [g.repo]: toggled(pickedOf(g.repo), k) }))}
              >
                {allProject ? null : offer.length === 0 ? (
                  <p className="m-0">
                    No kept project has the repo {g.repo}, so these tickets are not planned.{" "}
                    <a href={newProjectHref(g.repo)}>Keep a project for {g.repo}</a>
                  </p>
                ) : (
                  <Field id={`intake-plan-project-${i}`} label={`Project for ${g.repo}`} hint="The kept project whose options this repo's run uses">
                    {(p) => (
                      <select {...p} className={fieldClass} value={projectOf(g.repo)} onChange={(e) => setChosen((c) => ({ ...c, [g.repo]: e.target.value }))}>
                        {offer.map((pr) => (
                          <option key={pr.name} value={pr.name}>
                            {pr.name}
                          </option>
                        ))}
                      </select>
                    )}
                  </Field>
                )}
              </TicketGroup>
            );
          })}
        {projects && (
          <div>
            <Button disabled={busy || count === 0} onClick={() => void plan()}>
              Plan {count} tickets
            </Button>
          </div>
        )}
        {errors.map((e) => (
          <p key={e} role="alert" className={cn(alert, "m-0")}>
            {e}
          </p>
        ))}
        {started.map((s) => (
          <p key={s.run.id} role="status" className={cn(ok, "m-0")}>
            Run {s.run.id} is planning {s.repos.join(", ")}: {s.tickets.join(", ")}. <a href={planHref(s.run.id)}>Open run {s.run.id}'s plan</a>
          </p>
        ))}
      </div>
    </Section>
  );
}
