import { useId, useState, type FormEvent } from "react";
import type { ApiClient } from "@/api/client";
import type { ReworkResult } from "@/api/types";
import { Button } from "@/components/ui/button";

// sendBackable reports whether a ticket's pull request is open, so a person
// can send it back to its builder: afm refuses one merged or closed.
export const sendBackable = (t: { state: string; pr?: number; merge_commit?: string }) => t.state === "review" && Boolean(t.pr) && !t.merge_commit;

// sentText says what afm will do with the note.
const sentText = (r: ReworkResult) =>
  r.round > r.rounds
    ? `Sent back: pull request #${r.pr} already had ${r.rounds} rounds of changes, so afm holds it for a person with your note.`
    : `Sent back: pull request #${r.pr} gets round ${r.round} of ${r.rounds} with your note at the run's next poll.`;

// SendBackForm sends POST /tickets/{key}/rework with the person's note:
// one more round of the requested-changes flow, since GitHub does not let
// a person request changes on their own pull request. Nothing is sent
// until the person clicks Send back.
export function SendBackForm({ client, run, ticket }: { client: ApiClient; run: number | "latest"; ticket: string }) {
  const id = useId();
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const [said, setSaid] = useState<{ ok: boolean; text: string }>();
  async function send(e: FormEvent) {
    e.preventDefault();
    if (!note.trim()) return;
    setBusy(true);
    try {
      setSaid({ ok: true, text: sentText(await client.rework(ticket, run, { note: note.trim() })) });
      setNote("");
    } catch (err) {
      setSaid({ ok: false, text: `Not sent back: ${err instanceof Error ? err.message : String(err)}` });
    } finally {
      setBusy(false);
    }
  }
  return (
    <form onSubmit={send} className="flex flex-col gap-2">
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
      <div className="flex flex-wrap items-center gap-3">
        <Button type="submit" disabled={busy || !note.trim()}>
          Send back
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
    </form>
  );
}
