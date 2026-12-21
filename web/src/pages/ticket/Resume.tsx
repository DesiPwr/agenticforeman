import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import type { ApiClient } from "@/api/client";
import type { ResumeResult, Ticket } from "@/api/types";
import { Button } from "@/components/ui/button";
import type { RunRef } from "@/routes";

// resumedText says what builds a resumed ticket next: the run afm started
// on its approved plan, or the next plan, and why; then which review
// finding the note waived, if it asked to waive one, and which
// open decision holding the ticket it answered, if one did.
function resumedText(res: ResumeResult): string {
  return [nextText(res), res.waived, res.answered].filter(Boolean).join(" ");
}

function nextText(res: ResumeResult): string {
  if (res.rerun) return `Resumed: afm started run ${res.rerun} to build ${res.ticket} again on its approved plan.`;
  const status = res.status || "the queue";
  if (res.replan) return `Resumed: ${res.ticket} is back in ${status} and waits for the next plan, since ${res.replan}.`;
  return `Resumed: ${res.ticket} is back in ${status}; the next run picks it up.`;
}

// resumable reports whether a person can put the ticket back in the queue:
// afm is holding it, or it stalled.
export const resumable = (t: Ticket) => t.state === "held" || t.state === "stalled";

// resumeLabel is the button's name, saying what a waiting ticket waits for.
export const resumeLabel = (t: Ticket) => (t.waits_for ? `Resume with a note (${t.waits_for})` : "Resume with a note");

// ResumeForm sends POST /tickets/{key}/resume with the person's note. A
// ticket that still waits for another ticket or a person is resumed only
// after the person confirms, with the dialog naming what it waits for.
export function ResumeForm({ client, runRef, ticket }: { client: ApiClient; runRef: RunRef; ticket: Ticket }) {
  const id = useId();
  const [note, setNote] = useState("");
  const [asking, setAsking] = useState(false);
  const [busy, setBusy] = useState(false);
  const [said, setSaid] = useState<{ ok: boolean; text: string }>();
  async function resume(confirm: boolean) {
    setAsking(false);
    setBusy(true);
    try {
      const res = await client.resume(ticket.key, runRef, { note: note.trim(), confirm });
      setSaid({ ok: true, text: resumedText(res) });
    } catch (err) {
      setSaid({ ok: false, text: `Not resumed: ${err instanceof Error ? err.message : String(err)}` });
    } finally {
      setBusy(false);
    }
  }
  function submit(e: FormEvent) {
    e.preventDefault();
    if (ticket.waits_for) setAsking(true);
    else void resume(false);
  }
  return (
    <form onSubmit={submit} className="flex flex-col gap-2">
      <label htmlFor={id} className="text-[13px] font-semibold">
        Note for the builder
      </label>
      <textarea
        id={id}
        value={note}
        onChange={(e) => setNote(e.target.value)}
        rows={3}
        className="min-h-20 w-full rounded-lg border border-[#D1D5DB] bg-card p-3 text-ink focus-visible:outline-2 focus-visible:outline-accent dark:border-line"
      />
      {asking && ticket.waits_for ? (
        <ConfirmResume ticket={ticket.key} waits={ticket.waits_for} onConfirm={() => void resume(true)} onCancel={() => setAsking(false)} />
      ) : (
        <div className="flex flex-wrap items-center gap-3">
          <Button type="submit" disabled={busy}>
            Resume
          </Button>
          {said &&
            (said.ok ? (
              <span role="status" className="text-[13px] text-[#166534] dark:text-[#86EFAC]">
                {said.text}
              </span>
            ) : (
              <span role="alert" className="text-[13px] text-[#9A3412] dark:text-[#FDBA74]">
                {said.text}
              </span>
            ))}
        </div>
      )}
    </form>
  );
}

function ConfirmResume({ ticket, waits, onConfirm, onCancel }: { ticket: string; waits: string; onConfirm: () => void; onCancel: () => void }) {
  const id = useId();
  const confirm = useRef<HTMLButtonElement>(null);
  useEffect(() => confirm.current?.focus(), []);
  return (
    <div
      role="alertdialog"
      aria-labelledby={`${id}-title`}
      aria-describedby={`${id}-text`}
      onKeyDown={(e) => e.key === "Escape" && onCancel()}
      className="flex flex-col gap-3 rounded-xl border border-accent bg-accent-soft p-4"
    >
      <h3 id={`${id}-title`} className="m-0 text-[15px] font-semibold text-ink">
        Resume {ticket}?
      </h3>
      <p id={`${id}-text`} className="m-0 text-ink">
        {ticket} is {waits}. Resume it anyway?
      </p>
      <div className="flex flex-wrap gap-2">
        <Button ref={confirm} type="button" onClick={onConfirm}>
          Resume anyway
        </Button>
        <Button type="button" variant="ghost" className="border border-line" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </div>
  );
}
