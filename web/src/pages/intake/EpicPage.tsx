import { useCallback, useEffect, useId, useRef, useState, type ReactNode } from "react";
import type { ApiClient } from "@/api/client";
import type { AfmEvent, Epic, EpicApproval, EpicChange, EpicDraft } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Section } from "@/components/ui/section";
import { cn } from "@/lib/utils";
import { DecisionCard } from "@/pages/decisions/DecisionCard";
import { ActivityLines, useLive } from "./activity";
import { ApprovalsList, NeedsMeList } from "./needs";
import { intakeHref, planHref, runHref, ticketHref } from "@/routes";
import type { Subscribe } from "@/shell/useShell";
import { BuildEpic, BuildFrom } from "./BuildEpic";
import { DraftDetails, EditDraft } from "./Drafts";
import { changeTitle, countsNote, countsPoll, currentEpicStep, epicSteps, needsMe, planPoll, pluralOf, prdBadge, upperFirst } from "./epic";
import { clock, draftLabels, message, progressLine } from "./model";
import { ReadyToMerge } from "./ReadyToMerge";

const alert = "rounded-[14px] border border-[#FED7AA] bg-[#FFEDD5] p-4 text-[#9A3412]";

// maxActivity is how many of the agents' lines the page keeps.
const maxActivity = 200;

interface Props {
  client: ApiClient;
  events: Subscribe;
  epicKey: string;
  // part "drafts" shows only what waits on the person's review.
  part?: "drafts";
}

// EpicPage is one epic: one stage line with live progress, review's
// questions, every draft and change across versions with approve all, the
// setting to apply PRD changes without asking, and its versions' history.
export function EpicPage({ client, events, epicKey, part }: Props) {
  const [epic, setEpic] = useState<Epic>();
  const [error, setError] = useState<string>();
  const [readError, setReadError] = useState<string>();
  const [activity, setActivity] = useState<AfmEvent[]>([]);
  const [readyToMerge, setReadyToMerge] = useState(0);

  const reload = useCallback(
    () =>
      client.epic(epicKey).then(
        (e) => {
          setEpic(e);
          setReadError(undefined);
        },
        (err: unknown) => setReadError(message(err)),
      ),
    [client, epicKey],
  );
  useEffect(() => void reload(), [reload]);
  // The server says when the epic may have changed: its Now and Next move
  // on without a reload, at every stage.
  useLive(events, reload);
  // While the server still reads the tickets' statuses, read the epic again
  // to fill in the counts; the rest of the page shows meanwhile.
  useEffect(() => {
    if (!epic?.counts_refreshing) return undefined;
    const t = setTimeout(() => void reload(), countsPoll);
    return () => clearTimeout(t);
  }, [epic, reload]);
  // While the plan of its build is made, read the epic again, so the page
  // moves on by itself once the plan is recorded or fails.
  useEffect(() => {
    if (epic?.stage !== "planning") return undefined;
    const t = setTimeout(() => void reload(), planPoll);
    return () => clearTimeout(t);
  }, [epic, reload]);
  // The latest version's own stream: its agents' lines join the activity,
  // and a stage moving reads the epic again.
  const intake = epic?.intake;
  useEffect(() => {
    if (!intake) return undefined;
    return events({
      intake,
      onEvent: (e) => {
        if (e.kind === "intake_stage") void reload();
        else if (progressLine(e)) setActivity((a) => (a.some((x) => x.id === e.id) ? a : [...a, e].slice(-maxActivity)));
      },
    });
  }, [events, intake, reload]);

  if (!epic) {
    return readError ? (
      <p role="alert" className={alert}>
        Epic {epicKey} could not be read: {readError}
      </p>
    ) : (
      <p className="text-muted">Loading epic {epicKey}…</p>
    );
  }

  // act runs a person's call, then reads the epic again, since one
  // decision may create tickets or change the stage.
  async function act(call: () => Promise<unknown>) {
    setError(undefined);
    try {
      await call();
    } catch (err) {
      setError(message(err));
    }
    await reload();
  }

  // refresh reads the tickets' statuses from the tracker now, rather than
  // from the server's last read of them.
  async function refresh() {
    setError(undefined);
    try {
      setEpic(await client.refreshEpic(epicKey));
    } catch (err) {
      setError(message(err));
    }
  }

  async function setAutoApply(on: boolean) {
    setError(undefined);
    try {
      setEpic(await client.setEpicSettings(epicKey, { auto_apply: on }));
    } catch (err) {
      setError(message(err));
    }
  }

  const atWork = epic.stage === "reviewing" || epic.stage === "drafting";
  const questions = epic.questions.length > 0 && (
    <Section id="epic-questions" title="Questions">
      <ul aria-label="Questions" className="m-0 flex list-none flex-col divide-y divide-line p-0">
        {epic.questions.map((q) => (
          <li key={q.id} className="px-4.5 py-3.5">
            <DecisionCard client={client} events={events} decision={q} onAnswered={() => void reload()} />
          </li>
        ))}
      </ul>
    </Section>
  );
  const drafts = (epic.drafts.length > 0 || epic.changes.length > 0) && (
    <DraftList client={client} epic={epic} act={act} onApproved={reload} onError={setError} />
  );
  const failed = error && (
    <p role="alert" className={alert}>
      {error}
    </p>
  );
  // Needs you's Review drafts item opens only what waits on the person:
  // the questions, drafts and changes to approve.
  if (part === "drafts") {
    return (
      <>
        <h2 className="m-0 text-xl font-bold tracking-tight">Drafts to review · {epic.epic}</h2>
        {failed}
        {questions}
        {drafts || <p className="m-0 text-muted">No draft or change waits for approval.</p>}
        {(epic.uncarried?.length ?? 0) > 0 && <Uncarried clauses={epic.uncarried ?? []} />}
      </>
    );
  }
  return (
    <>
      <div className="flex flex-wrap items-baseline gap-3">
        <h1 className="m-0 text-2xl font-bold tracking-tight">{epic.epic}</h1>
        <span className="text-sm break-all text-muted">
          {epic.path}
          {epic.latest && <> · v{epic.latest}</>}
          {epic.repos.length > 0 && <> · {epic.repos.join(", ")}</>}
        </span>
        <p role="status" aria-label="Needs me" className="m-0 ml-auto rounded-full border border-line px-2.5 py-0.5 text-xs font-semibold">
          Needs me: {epic.needs_me?.count ?? needsMe(epic, readyToMerge)}
        </p>
        <Button variant="ghost" onClick={() => void refresh()}>
          Refresh
        </Button>
      </div>
      {epic.activity && <ActivityLines activity={epic.activity} of={{ epic: epic.epic, followed: true }} />}
      {epic.needs_me?.approvals && epic.needs_me.approvals.length > 0 && (
        <Section id="epic-approvals" title="Waiting on approval">
          <div className="flex flex-col gap-2 px-4.5 py-3.5">
            <ApprovalsList approvals={epic.needs_me.approvals} />
          </div>
        </Section>
      )}
      {epic.needs_me && (
        <Section id="epic-needs-me" title="Needs me">
          <div className="flex flex-col gap-2 px-4.5 py-3.5">
            <NeedsMeList needs={epic.needs_me} of={{ epic: epic.epic, followed: true }} />
          </div>
        </Section>
      )}
      {epic.github_limit && (
        <p role="status" className={alert}>
          {epic.github_limit}
        </p>
      )}
      <StageLine epic={epic} onRestart={() => void act(() => client.restartEpic(epicKey))}>
        <BuildEpic client={client} epic={epic} onBuilt={setEpic} onError={setError} />
      </StageLine>
      <BuildFrom epic={epic} />
      {epic.build_error && epic.stage !== "plan failed" && (
        <p role="alert" className={alert}>
          The last build of {epic.epic} did not start: {epic.build_error}
        </p>
      )}
      {failed}
      {(atWork || activity.length > 0) && <Activity events={activity} />}
      <ReadyToMerge client={client} epicKey={epicKey} onReady={setReadyToMerge} onMerged={() => void reload()} />
      {questions}
      {drafts}
      {(epic.uncarried?.length ?? 0) > 0 && <Uncarried clauses={epic.uncarried ?? []} />}
      <Settings epic={epic} onAutoApply={(on) => void setAutoApply(on)} />
      <History epic={epic} />
    </>
  );
}

// StageLine is the epic's one stage line, the stage at now marked, with
// following the PRD as a badge beside it, a sentence saying what it waits
// on, and what may be done next (children).
function StageLine({ epic, onRestart, children }: { epic: Epic; onRestart: () => void; children?: ReactNode }) {
  const at = currentEpicStep(epic.stage);
  const label = (s: string, current: boolean) => {
    if (s === "waiting") return epic.open > 0 ? `waiting on ${pluralOf(epic.open, "question", "questions")}` : "waiting on questions";
    if (s === "building" && current) return `building (${epic.built} of ${epic.created} built)`;
    return s;
  };
  const passed = (i: number) => i < at || (epicSteps[i] === "tickets created" && epic.created > 0);
  return (
    <div className="flex flex-col gap-3 rounded-[14px] border border-line bg-card p-5">
      <div className="flex flex-wrap items-center gap-3">
        <ol aria-label="Stages" className="m-0 flex list-none flex-wrap gap-2 p-0">
          {epicSteps.map((s, i) => (
            <li
              key={s}
              aria-current={i === at ? "step" : undefined}
              className={cn(
                "rounded-full px-2.5 py-0.5 text-xs font-semibold",
                i === at ? "bg-accent text-accent-on" : passed(i) ? "bg-accent-soft text-accent-ink" : "bg-ground text-muted",
              )}
            >
              {label(s, i === at)}
            </li>
          ))}
        </ol>
        <p role="status" aria-label="PRD" className="m-0 ml-auto rounded-full border border-line px-2.5 py-0.5 text-xs text-muted">
          {prdBadge(epic)}
        </p>
      </div>
      <p role="status" aria-label="Stage" className="m-0">
        <StageText epic={epic} />
      </p>
      {children}
      {epic.stopped_at && (
        <div>
          <Button variant="ghost" className="border border-line" onClick={onRestart}>
            Follow the PRD again
          </Button>
        </div>
      )}
    </div>
  );
}

function StageText({ epic }: { epic: Epic }) {
  const since = clock(epic.started_at);
  switch (epic.stage) {
    case "reading":
      return <>Reading the PRD from its repository.{epic.error && <> The last read failed: {epic.error}</>}</>;
    case "reviewing":
      return <>Reviewing the PRD against the repo, since {since}. It runs on the server: leaving this page does not stop it.</>;
    case "waiting":
      if (epic.open === 0) return <>Every question is answered; drafting has not started. Start it from the latest version's page in History.</>;
      return <>Waiting on {pluralOf(epic.open, "question", "questions")} for a person. Drafting goes on by itself once the last is answered.</>;
    case "drafting":
      return <>Drafting the tickets, since {since}. It runs on the server: leaving this page does not stop it.</>;
    case "drafts ready":
      return <>{pluralOf(epic.waiting, "draft or change waits", "drafts and changes wait")} for approval or creation. Approve all creates the tickets.</>;
    case "tickets created":
      return (
        <>
          <BuiltLine epic={epic} /> No ticket is left to build.
        </>
      );
    case "ready to build":
      return (
        <>
          <BuiltLine epic={epic} /> {epic.offered_again ? `${upperFirst(epic.offered_again)}. ` : null}
          {pluralOf(epic.to_build.length, "ticket waits", "tickets wait")} to be planned as one run; nothing builds until a person approves the plan.
        </>
      );
    case "planning":
    case "plan waiting for approval":
    case "plan failed":
      return <PlanText epic={epic} />;
    case "building":
      return <BuildingText epic={epic} />;
    case "built":
      return (
        <>
          <BuiltLine epic={epic} /> Every ticket is done.
        </>
      );
    case "failed":
      return <>Failed: {epic.error}.</>;
  }
  return <>{epic.stage}</>;
}

// PlanText says where the plan of the epic's build stands: being made,
// waiting for a person or failed, linking it once its run is recorded.
function PlanText({ epic }: { epic: Epic }) {
  const run = epic.build_run;
  switch (epic.stage) {
    case "planning":
      return (
        <>
          Planning the run of {pluralOf(epic.to_build.length, "ticket", "tickets")}; nothing builds until a person approves the plan.
          {run ? (
            <>
              {" "}
              <a href={planHref(run)}>Watch run {run}'s plan</a>
            </>
          ) : null}
        </>
      );
    case "plan failed":
      return (
        <>
          {run ? `Run ${run}'s plan failed` : "The plan failed"}: {epic.build_error ?? "no reason recorded"}. Plan it again below.
          {run ? (
            <>
              {" "}
              <a href={planHref(run)}>See run {run}'s plan</a>
            </>
          ) : null}
        </>
      );
  }
  return (
    <>
      Run {run}'s plan waits for approval. Nothing builds until a person approves it. {run ? <a href={planHref(run)}>Approve run {run}'s plan</a> : null}
    </>
  );
}

// BuildingText says where the epic's build stands: its plan being made or
// waiting for a person, its run building, or its tickets waiting to merge,
// with a link to the run or its plan.
function BuildingText({ epic }: { epic: Epic }) {
  const run = epic.build_run;
  if (epic.planning) return <>Planning the run of {pluralOf(epic.to_build.length, "ticket", "tickets")}; the plan then waits for a person.</>;
  if (!run) return <BuiltLine epic={epic} />;
  if (epic.build_run_state === "planned") {
    return (
      <>
        Run {run}'s plan waits for approval. Nothing builds until a person approves it. <a href={planHref(run)}>Approve run {run}'s plan</a>
      </>
    );
  }
  const doing =
    epic.build_run_state === "running"
      ? `Run ${run} is building.`
      : epic.build_run_state === "stopped" && !epic.freed_runs?.includes(run)
        ? `Run ${run} is stopped; continue it on its page or with afm run --continue ${run}.`
        : `Run ${run} is ${epic.build_run_state ?? "over"}; its tickets wait to merge or pass QA.`;
  return (
    <>
      <BuiltLine epic={epic} /> {doing} <a href={runHref(run)}>Open run {run}</a>
    </>
  );
}

// BuiltLine says how many tickets are created and built, and how far to
// trust the built count while the tracker is read or cannot be.
function BuiltLine({ epic }: { epic: Epic }) {
  const created = pluralOf(epic.created, "ticket", "tickets");
  const note = countsNote(epic);
  if (epic.counts_refreshing && !epic.counts_at && !epic.counts_error) return <>{created} created; reading the tracker for how many are built.</>;
  return (
    <>
      {created} created, {epic.built} built{note && <> ({note})</>}.
    </>
  );
}

// Activity is what the latest version's agents have written and the tools
// they used, newest last, as they come.
function Activity({ events }: { events: AfmEvent[] }) {
  return (
    <Section id="epic-activity" title="Activity">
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

interface DraftListProps {
  client: ApiClient;
  epic: Epic;
  act: (call: () => Promise<unknown>) => Promise<void>;
  onApproved: () => Promise<void>;
  onError: (msg: string | undefined) => void;
}

const inTracker = (d: EpicDraft) => d.state === "created" || d.state === "held";

// DraftList is every draft of the epic across versions and the changes new
// versions propose, one list, with approve all at the top.
function DraftList({ client, epic, act, onApproved, onError }: DraftListProps) {
  const [asking, setAsking] = useState(false);
  const [dismissingAll, setDismissingAll] = useState(false);
  const [result, setResult] = useState<EpicApproval>();
  const [editing, setEditing] = useState<string>();
  const changes = epic.changes.length;

  async function approveAll() {
    setAsking(false);
    onError(undefined);
    try {
      setResult(await client.approveEpic(epic.epic));
    } catch (err) {
      onError(message(err));
    }
    await onApproved();
  }

  // An epic started from existing tickets lists them here, with its drafts.
  const title = epic.existing ? "Tickets" : "Drafts";
  return (
    <Section id="epic-drafts" title={title}>
      {epic.existing && (
        <p className="m-0 px-4.5 pt-3.5 text-sm text-muted">
          These tickets were written before afm. Their PRD's first version is their baseline: it was not reviewed or drafted, and later versions propose
          changes to them here.
        </p>
      )}
      {epic.waiting > 0 && (
        <div className="flex flex-col gap-3 px-4.5 pt-3.5">
          {asking ? (
            <ConfirmApproveAll count={epic.waiting} epic={epic.epic} onConfirm={() => void approveAll()} onCancel={() => setAsking(false)} />
          ) : (
            <div className="flex flex-wrap gap-2">
              <Button onClick={() => setAsking(true)}>Approve all</Button>
              {changes > 0 && !dismissingAll && (
                <Button variant="ghost" className="border border-line" onClick={() => setDismissingAll(true)}>
                  Dismiss all changes
                </Button>
              )}
            </div>
          )}
          {dismissingAll && (
            <DismissForm
              label={`Why dismiss all ${pluralOf(changes, "change", "changes")}?`}
              confirm={`Dismiss ${changes}`}
              onDismiss={(reason) => void act(() => client.dismissEpicChanges(epic.epic, reason)).then(() => setDismissingAll(false))}
              onCancel={() => setDismissingAll(false)}
            />
          )}
        </div>
      )}
      {result && <ApprovalResult result={result} />}
      <ul aria-label={title} className="m-0 list-none divide-y divide-line p-0">
        {epic.changes.map((c) => (
          <ChangeItem
            key={`change-${c.id}`}
            change={c}
            onApprove={() => void act(() => approveChange(client, epic.epic, c.id))}
            onDismiss={(reason) => act(() => client.dismissEpicChange(epic.epic, c.id, reason))}
          />
        ))}
        {epic.drafts.map((d) => {
          const key = `${d.intake}/${d.id}`;
          return (
            <li key={key} className="flex flex-col gap-2 px-4.5 py-3.5">
              {editing === key ? (
                <EditDraft
                  draft={d}
                  onSave={(edit) => void act(() => client.editDraft(d.intake, d.id, edit)).then(() => setEditing(undefined))}
                  onCancel={() => setEditing(undefined)}
                />
              ) : (
                <DraftItem draft={d} onEdit={() => setEditing(key)} act={act} client={client} />
              )}
            </li>
          );
        })}
      </ul>
    </Section>
  );
}

// criteriaSourceText says where an existing ticket's criteria came from.
const criteriaSourceText: Record<NonNullable<EpicDraft["criteria_source"]>, string> = {
  found: "criteria found",
  recovered: "criteria recovered: confirm them",
  missing: "no criteria: held until they are written",
};

// Uncarried lists the latest version's clauses no ticket carries, for a
// person to settle: nothing drafts them.
function Uncarried({ clauses }: { clauses: string[] }) {
  return (
    <Section id="epic-uncarried" title="Clauses no ticket carries">
      <p className="m-0 px-4.5 pt-3.5 text-sm text-muted">No ticket of the epic names these clauses, and afm drafts nothing for them. Add them to a ticket or mark them.</p>
      <ul aria-label="Uncarried clauses" className="m-0 px-4.5 py-3.5 pl-9 font-mono text-xs">
        {clauses.map((c) => (
          <li key={c}>{c}</li>
        ))}
      </ul>
    </Section>
  );
}

function DraftItem({ client, draft: d, onEdit, act }: { client: ApiClient; draft: EpicDraft; onEdit: () => void; act: DraftListProps["act"] }) {
  return (
    <>
      <div className="flex flex-wrap items-baseline gap-3">
        <h3 className="m-0 text-[15px] font-semibold">{d.summary}</h3>
        <span className="rounded-full bg-ground px-2.5 py-0.5 text-xs font-semibold">{draftLabels[d.state] ?? d.state}</span>
        {d.ticket && <a href={ticketHref(d.ticket)}>{d.ticket}</a>}
        <span className="text-xs text-muted">
          v{d.version}
          {d.repo && <> · {d.repo}</>}
          {d.size && <> · {d.size}</>}
        </span>
        {d.criteria_source && <span className="text-xs text-muted">{criteriaSourceText[d.criteria_source]}</span>}
      </div>
      {d.problem && <p className="m-0 text-sm text-[#9A3412]">{d.problem}</p>}
      <DraftDetails draft={d} />
      <ul className="m-0 pl-5 text-sm">
        {d.criteria.map((c, i) => (
          <li key={i}>{c}</li>
        ))}
      </ul>
      {!inTracker(d) && (
        <div className="flex flex-wrap gap-2">
          <Button variant="ghost" aria-label={`Edit ${d.summary}`} onClick={onEdit}>
            Edit
          </Button>
          {d.state !== "dropped" && (
            <Button variant="ghost" aria-label={`Drop ${d.summary}`} onClick={() => void act(() => client.dropDraft(d.intake, d.id))}>
              Drop
            </Button>
          )}
          {d.state !== "approved" && (
            <Button aria-label={`Approve ${d.summary}`} onClick={() => void act(() => client.approveDraft(d.intake, d.id))}>
              Approve
            </Button>
          )}
        </div>
      )}
    </>
  );
}

// approveChange approves one change through the epic, as approve all does,
// so a change for a new clause gets a draft to carry it. What did not go
// through is thrown, for the page to show.
async function approveChange(client: ApiClient, epic: string, id: number) {
  const a = await client.approveEpicChange(epic, id);
  if (a.problems.length > 0) throw new Error(a.problems.join("; "));
}

// ChangeItem is a change a new version proposes, saying what approving it
// does to its ticket, with its clause's old and new wording. Dismiss asks
// why, then closes it without touching the tracker.
function ChangeItem({ change: c, onApprove, onDismiss }: { change: EpicChange; onApprove: () => void; onDismiss: (reason: string) => Promise<void> }) {
  const [dismissing, setDismissing] = useState(false);
  return (
    <li className="flex flex-col gap-2 px-4.5 py-3.5">
      <div className="flex flex-wrap items-baseline gap-3">
        <h3 className="m-0 text-[15px] font-semibold">{changeTitle(c)}</h3>
        <span className="rounded-full bg-ground px-2.5 py-0.5 text-xs font-semibold">Change</span>
        <span className="text-xs text-muted">
          v{c.version} · {c.new_clause ?? c.old_clause}
        </span>
      </div>
      {c.new_text && <p className="m-0 text-sm">Now: {c.new_text}</p>}
      {c.old_text && <p className="m-0 text-sm text-muted">Was: {c.old_text}</p>}
      {dismissing ? (
        <DismissForm
          label={`Why dismiss change ${c.id}?`}
          confirm="Dismiss"
          onDismiss={(reason) => void onDismiss(reason).then(() => setDismissing(false))}
          onCancel={() => setDismissing(false)}
        />
      ) : (
        <div className="flex flex-wrap gap-2">
          <Button variant="ghost" aria-label={`Dismiss change ${c.id}`} onClick={() => setDismissing(true)}>
            Dismiss
          </Button>
          <Button aria-label={`Approve change ${c.id}`} onClick={onApprove}>
            Approve
          </Button>
        </div>
      )}
    </li>
  );
}

// DismissForm asks why a change, or every change, is dismissed; dismissing
// needs a reason and writes nothing to the tracker.
function DismissForm({ label, confirm, onDismiss, onCancel }: { label: string; confirm: string; onDismiss: (reason: string) => void; onCancel: () => void }) {
  const [reason, setReason] = useState("");
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => input.current?.focus(), []);
  return (
    <form
      className="flex flex-wrap items-center gap-2"
      onSubmit={(e) => {
        e.preventDefault();
        if (reason.trim()) onDismiss(reason.trim());
      }}
      onKeyDown={(e) => e.key === "Escape" && onCancel()}
    >
      <input
        ref={input}
        aria-label={label}
        placeholder={label}
        value={reason}
        onChange={(e) => setReason(e.target.value)}
        className="min-w-64 flex-1 rounded-lg border border-line bg-card px-3 py-1.5 text-sm"
      />
      <Button type="submit" disabled={!reason.trim()}>
        {confirm}
      </Button>
      <Button type="button" variant="ghost" className="border border-line" onClick={onCancel}>
        Cancel
      </Button>
    </form>
  );
}

// ConfirmApproveAll asks before approve all, naming how many drafts and
// changes it approves and in which epic: tickets in the tracker are not
// taken back here.
function ConfirmApproveAll({ count, epic, onConfirm, onCancel }: { count: number; epic: string; onConfirm: () => void; onCancel: () => void }) {
  const titleId = useId();
  const confirm = useRef<HTMLButtonElement>(null);
  useEffect(() => confirm.current?.focus(), []);
  return (
    <div
      role="alertdialog"
      aria-labelledby={titleId}
      onKeyDown={(e) => e.key === "Escape" && onCancel()}
      className="flex flex-col gap-3 rounded-xl border border-accent bg-accent-soft p-4"
    >
      <h3 id={titleId} className="m-0 text-[15px] font-semibold text-ink">
        Approve {pluralOf(count, "draft or change", "drafts and changes")} in {epic}?
      </h3>
      <p className="m-0 text-ink">
        Each waiting draft is approved, every approved draft is created in the tracker, and each change is applied: an edit to an open ticket, or a new ticket for one
        finished, in review, or with work no builder can be told of. Dropped drafts are left as they are.
      </p>
      <div className="flex flex-wrap gap-2">
        <Button ref={confirm} onClick={onConfirm}>
          Approve {count}
        </Button>
        <Button variant="ghost" className="border border-line" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </div>
  );
}

function ApprovalResult({ result }: { result: EpicApproval }) {
  return (
    <div role="status" aria-label="Approve all" className="flex flex-col gap-1 px-4.5 pt-3.5 text-sm">
      <p className="m-0">{result.created.length > 0 ? `Created ${result.created.join(", ")}.` : "Nothing new was created."}</p>
      {(result.skipped ?? []).map((s, i) => (
        <p key={`skipped-${i}`} className="m-0 text-muted">
          {s}
        </p>
      ))}
      {result.problems.map((p, i) => (
        <p key={i} className="m-0 text-[#9A3412]">
          {p}
        </p>
      ))}
    </div>
  );
}

// Settings is the epic's setting to apply PRD changes without asking, and
// what afm applied on its own.
function Settings({ epic, onAutoApply }: { epic: Epic; onAutoApply: (on: boolean) => void }) {
  return (
    <Section id="epic-settings" title="Settings">
      <div className="flex flex-col gap-3 px-4.5 py-3.5">
        <label className="flex items-center gap-2">
          <input type="checkbox" checked={epic.auto_apply} onChange={(e) => onAutoApply(e.target.checked)} />
          Apply PRD changes without asking
        </label>
        <p className="m-0 text-sm text-muted">On, a new version's edits and new tickets go to the tracker at once, and are listed here.</p>
        {epic.applied.length > 0 && (
          <ul aria-label="Applied" className="m-0 pl-5 text-sm">
            {epic.applied.map((a, i) => (
              <li key={i}>{a}</li>
            ))}
          </ul>
        )}
      </div>
    </Section>
  );
}

// History links each version taken in to its version-by-version view.
function History({ epic }: { epic: Epic }) {
  if (epic.versions.length === 0) return null;
  return (
    <Section id="epic-history" title="History">
      <ul className="m-0 flex list-none flex-wrap gap-3 px-4.5 py-3.5">
        {epic.versions.map((v) => (
          <li key={v.id}>
            <a href={intakeHref(v.id)}>v{v.version}</a>
            {v.delta_from && <span className="text-xs text-muted"> from v{v.delta_from}</span>}
            {v.stage === "superseded" && <span className="text-xs text-muted"> superseded</span>}
          </li>
        ))}
      </ul>
    </Section>
  );
}
