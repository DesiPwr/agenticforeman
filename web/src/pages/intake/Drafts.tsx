import { useEffect, useId, useRef, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { CreateResult, Draft, DraftEdit } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Section } from "@/components/ui/section";
import { Field, fieldClass } from "@/pages/projects/fields";
import { ticketHref } from "@/routes";
import { draftLabels, message } from "./model";

interface Props {
  client: ApiClient;
  id: number;
  epic: string;
  drafts: Draft[];
  // editable is whether the intake is drafted and not yet created, the
  // only stage a person changes drafts in.
  editable: boolean;
  onChanged: (d: Draft) => void;
  // onCreated reads the intake again after approve all, which creates
  // tickets even when it fails part way.
  onCreated: () => Promise<void>;
  onError: (msg: string | undefined) => void;
}

// A draft in the tracker is past changing; the server refuses with 409.
const inTracker = (d: Draft) => d.state === "created" || d.state === "held";

// Drafts are the drafted tickets, each with its criteria; while the intake
// waits on a person they edit, drop or approve each, or approve all at once.
export function Drafts({ client, id, epic, drafts, editable, onChanged, onCreated, onError }: Props) {
  const [editing, setEditing] = useState<string>();
  const [asking, setAsking] = useState(false);
  const [result, setResult] = useState<CreateResult>();
  // Approve all approves the waiting drafts and creates them with the
  // ones already approved; dropped ones stay as they are.
  const waiting = drafts.some((d) => d.state === "draft");
  const toCreate = drafts.filter((d) => d.state === "draft" || d.state === "approved").length;

  async function approveAll() {
    setAsking(false);
    onError(undefined);
    try {
      setResult(await client.approveIntake(id));
    } catch (err) {
      onError(message(err));
    }
    await onCreated();
  }

  async function act(call: () => Promise<Draft>) {
    onError(undefined);
    try {
      onChanged(await call());
      setEditing(undefined);
    } catch (err) {
      onError(message(err));
    }
  }

  return (
    <Section id="intake-drafts" title="Drafts">
      {editable && waiting && (
        <div className="flex flex-col gap-3 px-4.5 pt-3.5">
          {asking ? (
            <ConfirmApproveAll count={toCreate} epic={epic} onConfirm={() => void approveAll()} onCancel={() => setAsking(false)} />
          ) : (
            <div>
              <Button onClick={() => setAsking(true)}>Approve all</Button>
            </div>
          )}
        </div>
      )}
      {result && <ApproveAllResult result={result} />}
      <ul aria-label="Drafts" className="m-0 list-none divide-y divide-line p-0">
        {drafts.map((d) => (
          <li key={d.id} className="flex flex-col gap-2 px-4.5 py-3.5">
            {editing === d.id ? (
              <EditDraft draft={d} onSave={(edit) => void act(() => client.editDraft(id, d.id, edit))} onCancel={() => setEditing(undefined)} />
            ) : (
              <>
                <div className="flex flex-wrap items-baseline gap-3">
                  <h3 className="m-0 text-[15px] font-semibold">{d.summary}</h3>
                  <span className="rounded-full bg-ground px-2.5 py-0.5 text-xs font-semibold">{draftLabels[d.state] ?? d.state}</span>
                  {d.ticket && <a href={ticketHref(d.ticket)}>{d.ticket}</a>}
                  <span className="text-xs text-muted">
                    {d.repo} · {d.size}
                  </span>
                </div>
                {d.problem && <p className="m-0 text-sm text-[#9A3412]">{d.problem}</p>}
                <DraftDetails draft={d} />
                <ul className="m-0 pl-5 text-sm">
                  {d.criteria.map((c, i) => (
                    <li key={i}>{c}</li>
                  ))}
                </ul>
                {editable && !inTracker(d) && (
                  <div className="flex flex-wrap gap-2">
                    <Button variant="ghost" aria-label={`Edit ${d.summary}`} onClick={() => setEditing(d.id)}>
                      Edit
                    </Button>
                    {d.state !== "dropped" && (
                      <Button variant="ghost" aria-label={`Drop ${d.summary}`} onClick={() => void act(() => client.dropDraft(id, d.id))}>
                        Drop
                      </Button>
                    )}
                    {d.state !== "approved" && (
                      <Button aria-label={`Approve ${d.summary}`} onClick={() => void act(() => client.approveDraft(id, d.id))}>
                        Approve
                      </Button>
                    )}
                  </div>
                )}
              </>
            )}
          </li>
        ))}
      </ul>
    </Section>
  );
}

// ConfirmApproveAll asks before approve all, naming how many tickets it
// creates and in which epic. Tickets in the tracker are not taken back
// here, so nothing is created until the person says so.
function ConfirmApproveAll({ count, epic, onConfirm, onCancel }: { count: number; epic: string; onConfirm: () => void; onCancel: () => void }) {
  const titleId = useId();
  const confirm = useRef<HTMLButtonElement>(null);
  useEffect(() => confirm.current?.focus(), []);
  const tickets = `${count} ${count === 1 ? "ticket" : "tickets"}`;
  return (
    <div
      role="alertdialog"
      aria-labelledby={titleId}
      onKeyDown={(e) => e.key === "Escape" && onCancel()}
      className="flex flex-col gap-3 rounded-xl border border-accent bg-accent-soft p-4"
    >
      <h3 id={titleId} className="m-0 text-[15px] font-semibold text-ink">
        Create {tickets} in {epic}?
      </h3>
      <p className="m-0 text-ink">Every waiting draft is approved, then every approved draft is created in the tracker. Dropped drafts are left as they are.</p>
      <div className="flex flex-wrap gap-2">
        <Button ref={confirm} onClick={onConfirm}>
          Create {tickets}
        </Button>
        <Button variant="ghost" className="border border-line" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </div>
  );
}

// ApproveAllResult is what approve all created, and each ticket held for
// a person with its problem.
function ApproveAllResult({ result }: { result: CreateResult }) {
  return (
    <div role="status" aria-label="Approve all" className="flex flex-col gap-1 px-4.5 pt-3.5 text-sm">
      <p className="m-0">{result.created.length > 0 ? `Created ${result.created.join(", ")}.` : "Nothing was created."}</p>
      {result.held.map((d) => (
        <p key={d.id} className="m-0 text-[#9A3412]">
          Held {d.ticket} ({d.summary}): {d.problem}
        </p>
      ))}
    </div>
  );
}

// DraftDetails is the rest of a draft as drafting wrote it: its description,
// kept as written, and each ticket it depends on with why.
export function DraftDetails({ draft }: { draft: Draft }) {
  const reasons = draft.depends_on_reasons ?? {};
  return (
    <>
      {draft.description && (
        <div aria-label="Description" className="m-0 text-sm whitespace-pre-wrap">
          {draft.description}
        </div>
      )}
      {draft.depends_on.length > 0 && (
        <ul aria-label="Depends on" className="m-0 pl-5 text-xs text-muted">
          {draft.depends_on.map((dep) => (
            <li key={dep}>{reasons[dep] ? `${dep}: ${reasons[dep]}` : dep}</li>
          ))}
        </ul>
      )}
    </>
  );
}

// EditDraft edits a draft's title, its criteria, one a line, and its
// description.
export function EditDraft({ draft, onSave, onCancel }: { draft: Draft; onSave: (e: DraftEdit) => void; onCancel: () => void }) {
  const [title, setTitle] = useState(draft.summary);
  const [criteria, setCriteria] = useState(draft.criteria.join("\n"));
  const [description, setDescription] = useState(draft.description ?? "");
  const lines = () =>
    criteria
      .split("\n")
      .map((c) => c.trim())
      .filter(Boolean);
  return (
    <div className="flex flex-col gap-3">
      <Field id={`draft-${draft.id}-title`} label="Title">
        {(p) => <input {...p} className={fieldClass} value={title} onChange={(e) => setTitle(e.target.value)} />}
      </Field>
      <Field id={`draft-${draft.id}-criteria`} label="Acceptance criteria" hint="One a line">
        {(p) => <textarea {...p} rows={5} className={`${fieldClass} py-2`} value={criteria} onChange={(e) => setCriteria(e.target.value)} />}
      </Field>
      <Field id={`draft-${draft.id}-description`} label="Description" hint="Markdown, written into the ticket as it is">
        {(p) => <textarea {...p} rows={8} className={`${fieldClass} py-2`} value={description} onChange={(e) => setDescription(e.target.value)} />}
      </Field>
      <div className="flex gap-2">
        <Button onClick={() => onSave({ title: title.trim(), criteria: lines(), description: description.trim() })}>Save</Button>
        <Button variant="ghost" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </div>
  );
}
