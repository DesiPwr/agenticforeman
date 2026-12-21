import { useCallback, useEffect, useState, type FormEvent } from "react";
import type { ApiClient } from "@/api/client";
import type { AfmEvent, Draft, RepoChoice } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Section } from "@/components/ui/section";
import { cn } from "@/lib/utils";
import { DecisionCard } from "@/pages/decisions/DecisionCard";
import { Field, fieldClass } from "@/pages/projects/fields";
import { ticketHref } from "@/routes";
import type { Subscribe } from "@/shell/useShell";
import { Drafts } from "./Drafts";
import { atWork, clock, createdKeys, currentStep, ledgerLabels, loadIntake, message, progressLine, rowCarrier, steps, type IntakeView } from "./model";
import { PlanTickets } from "./PlanTickets";
import { Versions } from "./Versions";

// maxActivity is how many of the agents' lines the page keeps.
const maxActivity = 200;

const alert ="rounded-[14px] border border-[#FED7AA] bg-[#FFEDD5] p-4 text-[#9A3412]";

interface Props {
  client: ApiClient;
  events: Subscribe;
  id: number;
}

// IntakeDetail is one intake: its stage and what it waits on, the ledger
// of clauses and the drafts carrying them, and once its tickets exist,
// planning them.
export function IntakeDetail({ client, events, id }: Props) {
  const [view, setView] = useState<IntakeView>();
  const [error, setError] = useState<string>();
  const [activity, setActivity] = useState<AfmEvent[]>([]);

  const reload = useCallback(() => loadIntake(client, id).then(setView, (err: unknown) => setError(message(err))), [client, id]);
  useEffect(() => void reload(), [reload]);
  // The intake's own stream: its agents' lines join the activity, and a
  // stage moving reads the intake again.
  useEffect(
    () =>
      events({
        intake: id,
        onEvent: (e) => {
          if (e.kind === "intake_stage") void reload();
          else if (progressLine(e)) setActivity((a) => (a.some((x) => x.id === e.id) ? a : [...a, e].slice(-maxActivity)));
        },
      }),
    [events, id, reload],
  );

  if (!view) {
    return error ? (
      <p role="alert" className={alert}>
        Intake {id} could not be read: {error}
      </p>
    ) : (
      <p className="text-muted">Loading intake {id}…</p>
    );
  }

  // changed swaps in the draft a call answered with. A draft that comes
  // back in the tracker means the last decision created the tickets, which
  // changes the stage and the ledger, so the intake is read again.
  function changed(d: Draft) {
    if (d.state === "created" || d.state === "held") {
      void reload();
      return;
    }
    setView((v) => v && { ...v, drafts: v.drafts.map((x) => (x.id === d.id ? d : x)) });
  }

  const { status, stage } = view;
  const open = status.questions.filter((q) => q.state === "open");
  return (
    <>
      <div className="flex flex-wrap items-baseline gap-3">
        <h1 className="m-0 text-2xl font-bold tracking-tight">
          {status.name} v{status.version}
        </h1>
        <span className="text-sm text-muted">
          {status.epic} · {view.ledger.rows.length} clauses
        </span>
      </div>
      <Stage view={view} />
      {error && (
        <p role="alert" className={alert}>
          {error}
        </p>
      )}
      <Versions client={client} id={id} epic={status.epic} name={status.name} />
      {(stage === "unreviewed" || stage === "ready" || stage === "failed") && (
        <Review client={client} id={id} recorded={status.repo} choices={status.repos ?? []} onDone={reload} onError={setError} />
      )}
      {(atWork(stage) || activity.length > 0) && <Activity events={activity} />}
      {stage === "questions" && open.length > 0 && (
        <Section id="intake-questions" title="Questions">
          <ul aria-label="Questions" className="m-0 flex list-none flex-col divide-y divide-line p-0">
            {open.map((q) => (
              <li key={q.id} className="px-4.5 py-3.5">
                <DecisionCard client={client} events={events} decision={q} onAnswered={() => void reload()} />
              </li>
            ))}
          </ul>
        </Section>
      )}
      {stage === "created" && <PlanTickets client={client} epic={status.epic} drafts={view.drafts} />}
      <Ledger view={view} />
      {view.drafts.length > 0 && (
        <Drafts
          client={client}
          id={id}
          epic={status.epic}
          drafts={view.drafts}
          editable={stage === "drafts"}
          onError={setError}
          onChanged={changed}
          onCreated={reload}
        />
      )}
    </>
  );
}

// Stage says where the intake stands and what it waits on, above the row
// of stages.
function Stage({ view }: { view: IntakeView }) {
  const at = steps.findIndex((s) => s.stage === currentStep(view.stage));
  return (
    <div className="flex flex-col gap-3 rounded-[14px] border border-line bg-card p-5">
      <ol aria-label="Stages" className="m-0 flex list-none flex-wrap gap-2 p-0">
        {steps.map((s, i) => (
          <li
            key={s.stage}
            aria-current={i === at ? "step" : undefined}
            className={cn(
              "rounded-full px-2.5 py-0.5 text-xs font-semibold",
              i === at ? "bg-accent text-accent-on" : i < at ? "bg-accent-soft text-accent-ink" : "bg-ground text-muted",
            )}
          >
            {s.label}
          </li>
        ))}
      </ol>
      <p role="status" aria-label="Stage" className="m-0">
        <StageText view={view} />
      </p>
    </div>
  );
}

function StageText({ view }: { view: IntakeView }) {
  const { status, stage } = view;
  switch (stage) {
    case "unreviewed":
      return <>Not reviewed yet. Name the repo the tickets are for, and afm reviews the requirements against it, then drafts the tickets.</>;
    case "reviewing":
      return (
        <>
          Reviewing the requirements against the repo, since {clock(status.started_at)}. It runs on the server: leaving this page does not stop it.
        </>
      );
    case "drafting":
      return <>Drafting the tickets and the ledger, since {clock(status.started_at)}. It runs on the server: leaving this page does not stop it.</>;
    case "failed":
      return <>Review or drafting failed: {status.error}. Start it again for the repo.</>;
    case "questions":
      return (
        <>
          Waiting on {status.open} {status.open === 1 ? "question" : "questions"} for a person. Answer them here; drafting starts once none is open.
        </>
      );
    case "ready":
      return <>Every question is answered. Draft the tickets for the repo.</>;
    case "superseded":
      return <>Superseded: a newer version of this document was taken in before this one was drafted, so it is never drafted.</>;
    case "drafts": {
      const left = status.uncarried?.length ?? view.ledger.uncarried.length;
      return left > 0 ? (
        <>
          {left} {left === 1 ? "clause is" : "clauses are"} not carried yet: a draft must carry each, or it is marked nothing to build or deferred. Approve, edit or drop each draft.
        </>
      ) : (
        <>Every clause is carried. Approve, edit or drop each draft; nothing reaches the tracker before that.</>
      );
    }
    case "created": {
      const held = view.drafts.filter((d) => d.state === "held").length;
      return (
        <>
          Tickets created in the tracker: {createdKeys(view.drafts).join(", ")}.{held > 0 && <> {held} held: see the drafts.</>}
        </>
      );
    }
  }
}

// Activity is what the intake's agents have written and the tools they
// used, newest last, as they come.
function Activity({ events }: { events: AfmEvent[] }) {
  return (
    <Section id="intake-activity" title="Activity">
      {events.length === 0 ? (
        <p className="m-0 px-4.5 py-3.5 text-muted">Waiting for the agent's first line…</p>
      ) : (
        <ol aria-label="Activity" className="m-0 flex max-h-80 list-none flex-col gap-1 overflow-y-auto px-4.5 py-3.5 font-mono text-xs">
          {events.map((e) => (
            <li key={e.id}>
              <span className="text-muted">{e.subject.replace(/^intake-/, "")}</span> {progressLine(e)}
            </li>
          ))}
        </ol>
      )}
    </Section>
  );
}

interface ReviewProps {
  client: ApiClient;
  id: number;
  recorded?: string;
  choices: RepoChoice[];
  onDone: () => Promise<void>;
  onError: (msg: string | undefined) => void;
}

// Review runs POST /intake/{id}/draft: review first, then, with no
// question open, drafting. An intake with a repo recorded runs there in one
// click, the field shown only to change it; one without offers the stack
// recipes' repos. The server answers once the work has started, and the
// page follows it from there.
function Review({ client, id, recorded, choices, onDone, onError }: ReviewProps) {
  const [repo, setRepo] = useState(recorded ?? "");
  const [changing, setChanging] = useState(!recorded);
  const [busy, setBusy] = useState(false);

  async function submit(e: FormEvent) {
    e.preventDefault();
    onError(undefined);
    const given = repo.trim();
    if (changing && !given) {
      onError("Give the repo the tickets are for.");
      return;
    }
    setBusy(true);
    try {
      // The server uses the recorded repo when none is sent.
      await client.draftIntake(id, changing && given !== recorded ? { repo: given } : {});
      await onDone();
    } catch (err) {
      onError(message(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form aria-label="Review and draft" onSubmit={(e) => void submit(e)} className="flex flex-wrap items-end gap-3">
      {changing ? (
        <>
          <Field id="intake-repo" label="Repo" hint="A folder on this machine: the repo the tickets are for, which review reads">
            {(p) => <input {...p} className={fieldClass} value={repo} onChange={(e) => setRepo(e.target.value)} />}
          </Field>
          {!recorded && choices.length > 0 && <RecipeRepos choices={choices} onPick={setRepo} />}
        </>
      ) : (
        <p className="m-0 flex min-h-10 items-center gap-2 text-sm">
          <span className="text-muted">Repo</span> <span className="font-mono">{recorded}</span>
        </p>
      )}
      <Button type="submit" disabled={busy}>
        {busy ? "Starting…" : "Review and draft"}
      </Button>
      {!changing && (
        <Button type="button" variant="ghost" onClick={() => setChanging(true)}>
          Change repo
        </Button>
      )}
    </form>
  );
}

// RecipeRepos offers the pack's stack recipes' repos for an intake with no
// repo recorded. A recipe names a GitHub repo, so only those a kept project
// gives a folder for can be picked.
function RecipeRepos({ choices, onPick }: { choices: RepoChoice[]; onPick: (dir: string) => void }) {
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <label htmlFor="intake-recipe-repo" className="text-[13px] font-medium">
        Stack recipe's repo
      </label>
      <select id="intake-recipe-repo" className={fieldClass} value="" onChange={(e) => onPick(e.target.value)}>
        <option value="" disabled>
          Pick one…
        </option>
        {choices.map((c) => (
          <option key={c.recipe} value={c.dir ?? ""} disabled={!c.dir}>
            {c.github} {c.dir ? `(${c.dir})` : "(no project gives its folder)"}
          </option>
        ))}
      </select>
    </div>
  );
}

// Ledger is every clause and what carries it: a draft (its ticket once
// created), a ticket, nothing to build, or a deferral and its reason.
function Ledger({ view }: { view: IntakeView }) {
  const drafts = new Map(view.drafts.map((d) => [d.id, d]));
  return (
    <Section id="intake-ledger" title="Ledger">
      <div className="overflow-x-auto">
        <table aria-label="Ledger" className="w-full border-collapse text-sm">
          <thead>
            <tr className="text-left text-muted">
              <th className="px-4.5 py-2 font-medium">Clause</th>
              <th className="px-4.5 py-2 font-medium">Text</th>
              <th className="px-4.5 py-2 font-medium">Status</th>
              <th className="px-4.5 py-2 font-medium">Carried by</th>
            </tr>
          </thead>
          <tbody>
            {view.ledger.rows.map((r) => {
              const carriers = (r.drafts ?? []).flatMap((id) => drafts.get(id) ?? []);
              return (
                <tr key={r.clause.id} className="border-t border-line align-top">
                  <td className="px-4.5 py-2 font-mono whitespace-nowrap" title={r.clause.id}>
                    {r.clause.requirement}.s{r.clause.sentence}
                  </td>
                  <td className="px-4.5 py-2">
                    {r.clause.label && <span className="font-semibold">{r.clause.label}: </span>}
                    {r.clause.text}
                  </td>
                  <td className="px-4.5 py-2">
                    <div className="whitespace-nowrap">{ledgerLabels[r.status] ?? r.status}</div>
                    {r.flags?.map((f, i) => (
                      <div key={i} className="text-[#9A3412]">
                        Flagged: {f.draft} "{f.criterion}": {f.why}
                      </div>
                    ))}
                  </td>
                  <td className="px-4.5 py-2">
                    {carriers.length > 0
                      ? carriers.map((d) => (
                          <div key={d.id}>
                            {d.ticket && (
                              <>
                                <a href={ticketHref(d.ticket)}>{d.ticket}</a>{" "}
                              </>
                            )}
                            {d.summary}
                          </div>
                        ))
                      : rowCarrier(r)}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </Section>
  );
}
