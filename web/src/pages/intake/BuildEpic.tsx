import { useEffect, useState, type FormEvent } from "react";
import type { ApiClient } from "@/api/client";
import { defaultEpicBuild, type Epic, type EpicBuildOptions, type Project } from "@/api/types";
import { Button } from "@/components/ui/button";
import { matchesRepo, repoChoices, type RepoChoice } from "@/pages/plan/picker";
import { Field, fieldClass } from "@/pages/projects/fields";
import { newProjectHref } from "@/routes";
import { buildLabel, pluralOf } from "./epic";
import { message } from "./model";

interface Props {
  client: ApiClient;
  epic: Epic;
  onBuilt: (e: Epic) => void;
  onError: (msg: string | undefined) => void;
}

// BuildEpic is the button that plans an epic's tickets to build as one run,
// shown only while the server says a build may start. The first build asks
// which kept project each repo of the epic takes its options from, and the
// run's builders and usage limits, which the server keeps; later builds
// use the kept ones.
export function BuildEpic({ client, epic, onBuilt, onError }: Props) {
  const [asking, setAsking] = useState(false);
  const [busy, setBusy] = useState(false);
  // planned is how many tickets the build sent asked the architect to
  // plan, once sent, so the page says a plan is being made and will need
  // approval rather than leave it to be taken for an approval.
  const [planned, setPlanned] = useState<number>();
  if (!epic.can_build) {
    if (planned === undefined || !(epic.planning || epic.stage === "planning")) return null;
    return (
      <p role="status" aria-label="Plan under way" className="m-0 text-sm">
        afm&apos;s architect is making the plan of {pluralOf(planned, "ticket", "tickets")} now. Nothing builds yet: when the plan is ready it waits on this
        page for your approval.
      </p>
    );
  }

  async function build(o: Partial<EpicBuildOptions>) {
    setBusy(true);
    onError(undefined);
    try {
      const count = epic.to_build.length;
      onBuilt(await client.buildEpic(epic.epic, o));
      setPlanned(count);
      setAsking(false);
    } catch (err) {
      onError(message(err));
    } finally {
      setBusy(false);
    }
  }

  if (asking) return <BuildForm client={client} epic={epic} busy={busy} onBuild={(o) => void build(o)} onCancel={() => setAsking(false)} />;
  return (
    <div>
      <Button disabled={busy} onClick={() => (epic.build_options ? void build({}) : setAsking(true))}>
        {buildLabel(epic)}
      </Button>
    </div>
  );
}

// BuildFrom lists the kept project each repo of an epic takes its options
// from, once its first build kept them.
export function BuildFrom({ epic }: { epic: Epic }) {
  const o = epic.build_options;
  if (!o) return null;
  const rows = o.repos?.length ? o.repos : epic.repos.map((repo) => ({ repo, project: o.project }));
  return (
    <ul aria-label="Options from" className="m-0 flex list-none flex-wrap gap-x-4 gap-y-1 p-0 text-sm text-muted">
      {rows.map((r) => (
        <li key={r.repo}>
          {r.repo}: project {r.project}
        </li>
      ))}
    </ul>
  );
}

interface FormProps {
  client: ApiClient;
  epic: Epic;
  busy: boolean;
  onBuild: (o: Partial<EpicBuildOptions>) => void;
  onCancel: () => void;
}

// BuildForm is the short form an epic's first build asks: each repo of the
// epic with the kept project it takes its options from, a project holding
// every repo offered first, and the builders and usage limits, defaulting
// to the server's. A repo no kept project holds is named with a link to
// keep one, and Plan stays off until it has one.
function BuildForm({ client, epic, busy, onBuild, onCancel }: FormProps) {
  const [projects, setProjects] = useState<Project[]>();
  const [picked, setPicked] = useState<Record<string, string>>({});
  const [builders, setBuilders] = useState(defaultEpicBuild.builders);
  const [usageMax, setUsageMax] = useState(defaultEpicBuild.usage_max);
  const [weeklyCap, setWeeklyCap] = useState(defaultEpicBuild.weekly_cap);

  useEffect(() => {
    client.projects().then(setProjects, () => setProjects([]));
  }, [client]);

  const choices = projects ? repoChoices(projects, epic.repos) : [];
  const chosen = choices.map((c) => ({ repo: c.repo, project: picked[c.repo] || c.projects[0] || "" }));
  const missing = chosen.filter((c) => !c.project).map((c) => c.repo);
  const ready = projects !== undefined && missing.length === 0;

  function submit(e: FormEvent) {
    e.preventDefault();
    if (!ready || !projects) return;
    const limits = { builders, usage_max: usageMax, weekly_cap: weeklyCap };
    const one = projects.find((p) => chosen.every((c) => c.project === p.name) && epic.repos.every((r) => matchesRepo(p, r)));
    onBuild(one ? { project: one.name, ...limits } : { repos: chosen, ...limits });
  }

  return (
    <form aria-label="Build options" onSubmit={submit} className="flex flex-col gap-3 rounded-xl border border-line p-4">
      <p className="m-0 text-sm text-muted">The first build keeps these for every later build of {epic.epic}. Nothing builds until a person approves the plan.</p>
      {choices.map((c) => (
        <RepoRow key={c.repo} choice={c} value={picked[c.repo] || c.projects[0] || ""} onPick={(p) => setPicked((o) => ({ ...o, [c.repo]: p }))} />
      ))}
      <div className="flex flex-wrap gap-3">
        <Field id="epic-build-builders" label="Builders">
          {(p) => <input {...p} type="number" min={1} className={fieldClass} value={builders} onChange={(e) => setBuilders(Number(e.target.value))} />}
        </Field>
        <Field id="epic-build-usage-max" label="Usage max">
          {(p) => (
            <input {...p} type="number" min={0.01} max={1} step={0.01} className={fieldClass} value={usageMax} onChange={(e) => setUsageMax(Number(e.target.value))} />
          )}
        </Field>
        <Field id="epic-build-weekly-cap" label="Weekly cap">
          {(p) => (
            <input {...p} type="number" min={0.01} max={1} step={0.01} className={fieldClass} value={weeklyCap} onChange={(e) => setWeeklyCap(Number(e.target.value))} />
          )}
        </Field>
      </div>
      {missing.length > 0 && (
        <p role="status" aria-label="Why Plan is off" className="m-0 text-sm text-muted">
          Save and make the plan stays off until {missing.join(", ")} {missing.length === 1 ? "has" : "have"} a kept project.
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" disabled={busy || !ready}>
          Save and make the plan
        </Button>
        <Button type="button" variant="ghost" className="border border-line" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </form>
  );
}

// RepoRow is one repo of the epic: the kept project it takes its options
// from, to pick among those holding it, or, when none does, a link to keep
// one prefilled with the repo.
function RepoRow({ choice, value, onPick }: { choice: RepoChoice; value: string; onPick: (project: string) => void }) {
  if (choice.projects.length === 0) {
    return (
      <p className="m-0">
        No kept project holds {choice.repo}.{" "}
        <a href={newProjectHref(choice.repo)}>Keep a project for {choice.repo}</a>
      </p>
    );
  }
  return (
    <Field id={`epic-build-project-${choice.repo}`} label={`Project for ${choice.repo}`} hint="The kept project whose path, base branch, checks, test command and builder patterns this repo uses">
      {(p) => (
        <select {...p} className={fieldClass} value={value} onChange={(e) => onPick(e.target.value)}>
          {choice.projects.map((name) => (
            <option key={name} value={name}>
              {name}
            </option>
          ))}
        </select>
      )}
    </Field>
  );
}
