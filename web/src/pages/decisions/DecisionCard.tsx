import { useEffect, useId, useRef, useState } from "react";
import { ApiError, type ApiClient } from "@/api/client";
import type { AppliedStep, PersonDecision } from "@/api/types";
import { Button } from "@/components/ui/button";
import { ticketHref } from "@/routes";
import type { Subscribe } from "@/shell/useShell";

interface Props {
  client: ApiClient;
  events: Subscribe;
  decision: PersonDecision;
  // onAnswered hears of the answer that stands, given here or elsewhere.
  onAnswered?: (d: PersonDecision) => void;
}

const message = (err: unknown) => (err instanceof Error ? err.message : String(err));

// DecisionCard is one decision the architect put to a person, in the inbox
// and on the page of a ticket it holds. Open, it offers each option with
// the recommended one marked and a note; answered, it says who chose what
// and when, then what afm did with it as each step lands.
export function DecisionCard({ client, events, decision, onAnswered }: Props) {
  const [d, setD] = useState(decision);
  const [note, setNote] = useState("");
  const [asking, setAsking] = useState<number>();
  const [refused, setRefused] = useState<string>();
  // Which run applies the answer, as only the answer's response says.
  const [applies, setApplies] = useState<string>();
  // Where the decision is asked in the tracker, as only the ask's response
  // says, or why it could not be.
  const [asked, setAsked] = useState<string>();
  const [notAsked, setNotAsked] = useState<string>();
  // The one-line question written here for a decision whose asker wrote
  // none: afm never files one with its question cut short.
  const [title, setTitle] = useState("");
  const id = useId();
  useApplying(client, events, d, setD);

  async function askInTracker() {
    setNotAsked(undefined);
    try {
      const got = d.needs_title ? await client.askDecision(d.id, title.trim()) : await client.askDecision(d.id);
      setD(got);
      setAsked(got.asked);
    } catch (err) {
      setNotAsked(message(err));
    }
  }

  async function decide(option: number) {
    setAsking(undefined);
    setRefused(undefined);
    try {
      const got = await client.answerDecision(d.id, { option: String(option), note });
      setD(got);
      setApplies(got.applies);
      onAnswered?.(got);
    } catch (err) {
      setRefused(message(err));
      // Answered elsewhere first: that answer stands, so show it.
      if (err instanceof ApiError && err.status === 409) {
        client.decision(d.id).then((got) => {
          setD(got);
          onAnswered?.(got);
        }, () => {});
      }
    }
  }

  function cancel(option: number) {
    setAsking(undefined);
    document.getElementById(`${id}-decide-${option}`)?.focus();
  }

  const open = d.state === "open";
  return (
    <article aria-labelledby={`${id}-q`} className="flex min-w-0 flex-col gap-3">
      <span className="text-[13px] text-muted">
        From {d.asker} · decision {d.id}
        {d.tracker_key && (
          <>
            {" · also asked in "}
            {d.tracker_url ? <a href={d.tracker_url}>{d.tracker_key}</a> : d.tracker_key}
          </>
        )}
      </span>
      <h3 id={`${id}-q`} className="m-0 text-[15px] font-semibold break-words">
        {d.question}
      </h3>
      {d.intake_id ? <IntakeQuestion d={d} /> : <Tickets d={d} />}
      {refused && (
        <p role="alert" className="m-0 rounded-xl border border-[#FED7AA] bg-[#FFEDD5] p-3 text-[#9A3412]">
          Not answered: {refused}
        </p>
      )}
      {notAsked && (
        <p role="alert" className="m-0 rounded-xl border border-[#FED7AA] bg-[#FFEDD5] p-3 text-[#9A3412]">
          Not asked in the tracker: {notAsked}
        </p>
      )}
      {d.tracker_key && <InTrackerBecause d={d} />}
      {open && asked && <p className="m-0 text-[13px] text-muted break-words">{asked}</p>}
      {open && d.can_ask && !d.tracker_key && (
        <div className="flex flex-col gap-1.5">
          {d.needs_title && (
            <>
              <label htmlFor={`${id}-title`} className="text-[13px] font-medium">
                One-line question for the tracker (at most 80 characters, ending with ?)
              </label>
              <input
                id={`${id}-title`}
                value={title}
                maxLength={80}
                onChange={(e) => setTitle(e.target.value)}
                className="min-h-10 w-full rounded-lg border border-line bg-card px-3 py-2 text-sm text-ink"
              />
            </>
          )}
          <Button
            variant="ghost"
            className="self-start border border-line"
            disabled={d.needs_title && !title.trim().endsWith("?")}
            onClick={() => void askInTracker()}
          >
            Ask in the tracker
          </Button>
        </div>
      )}
      {open ? (
        <>
          {d.tracker_answer && (
            <p role="note" aria-label="Answer in the tracker" className="m-0 rounded-xl border border-line p-3 break-words">
              {d.tracker_answer_by ?? "Someone"} answered in {d.tracker_key}: “{d.tracker_answer}”. It names none of the options; pick the one it
              means.
            </p>
          )}
          <ol aria-label="Options" className="m-0 flex list-none flex-col gap-2 p-0">
            {d.options.map((text, i) => {
              const n = i + 1;
              return (
                <li key={n} className="flex flex-col gap-2 rounded-xl border border-line p-3">
                  <Option n={n} text={text} d={d} />
                  <Button
                    id={`${id}-decide-${n}`}
                    variant={n === d.recommended ? "default" : "ghost"}
                    className={n === d.recommended ? "self-start" : "self-start border border-line"}
                    aria-label={`Decide option ${n}: ${text}`}
                    onClick={() => setAsking(n)}
                  >
                    Decide
                  </Button>
                  {asking === n && <Confirm n={n} text={text} d={d} onConfirm={() => void decide(n)} onCancel={() => cancel(n)} />}
                </li>
              );
            })}
          </ol>
          <div className="flex flex-col gap-1.5">
            <label htmlFor={`${id}-note`} className="text-[13px] font-medium">
              Note (optional, goes with your answer)
            </label>
            <textarea
              id={`${id}-note`}
              value={note}
              onChange={(e) => setNote(e.target.value)}
              rows={2}
              className="min-h-10 w-full rounded-lg border border-line bg-card px-3 py-2 text-sm text-ink"
            />
          </div>
        </>
      ) : (
        <Answered d={d} applies={applies} />
      )}
    </article>
  );
}

// useApplying reads an answered decision again on each live event until
// afm has applied it, so each step shows as it lands.
function useApplying(client: ApiClient, events: Subscribe, d: PersonDecision, setD: (d: PersonDecision) => void) {
  const live = d.state !== "open" && !d.applied_at;
  useEffect(() => {
    if (!live) return;
    return events({
      onEvent: () => {
        client.decision(d.id).then(setD, () => {});
      },
    });
  }, [client, events, d.id, live, setD]);
}

// InTrackerBecause says why a decision has a question ticket: every
// decision goes to the operator first, so one in the tracker was asked
// there or is the product owner's alone to decide.
function InTrackerBecause({ d }: { d: PersonDecision }) {
  let why: string;
  switch (d.in_tracker_because) {
    case "asked":
      why = "In the tracker because a person asked it there.";
      break;
    case "product-owner":
      why = `In the tracker because only the product owner can decide it: it would change ${d.requirement ?? "a requirement"}.`;
      break;
    case "kind":
      why = `In the tracker because the pack files ${d.kind ?? "its"} decisions there.`;
      break;
    case "intake":
      why = "In the tracker because the pack files intake review's questions there.";
      break;
    default:
      return null;
  }
  return <p className="m-0 text-[13px] text-muted break-words">{why}</p>;
}

function Tickets({ d }: { d: PersonDecision }) {
  return (
    <span className="flex flex-wrap items-center gap-x-2 text-[13px] text-muted">
      Affects
      {d.tickets.map((t) => (
        <a key={t} href={ticketHref(t, d.run_id)} className="inline-flex min-h-10 items-center font-mono">
          {t}
        </a>
      ))}
      {d.hold.length > 0 && <span className="min-w-0 wrap-anywhere">· Holds {d.hold.join(", ")}</span>}
    </span>
  );
}

// IntakeQuestion says which intake and epic a review question is for, who
// decides it and the clauses it settles. It has no run, so the epic is not
// a ticket page.
function IntakeQuestion({ d }: { d: PersonDecision }) {
  const clauses = d.clauses ?? [];
  return (
    <span className="flex flex-wrap items-center gap-x-2 text-[13px] text-muted">
      <span>
        Intake {d.intake_id} for {d.tickets.join(", ")} · {d.owner ?? "a person"} decides · drafting waits for it
      </span>
      {clauses.length > 0 && <span>· About</span>}
      {clauses.map((c) => (
        <span key={c} className="font-mono break-all">
          {c}
        </span>
      ))}
    </span>
  );
}

function Option({ n, text, d }: { n: number; text: string; d: PersonDecision }) {
  return (
    <div className="flex flex-col gap-1">
      <span className="flex flex-wrap items-center gap-2">
        {/* min-w-0 lets the text shrink in its flex row, so a long path
            wraps inside the card. */}
        <span className="min-w-0 wrap-anywhere">
          {n}. {text}
        </span>
        {n === d.recommended && <span className="rounded-full bg-accent-soft px-2.5 py-0.5 text-xs font-semibold text-accent-ink">Recommended</span>}
      </span>
      {n === d.recommended && <span className="text-[13px] wrap-anywhere text-muted">Why: {d.reason}</span>}
    </div>
  );
}

// Confirm asks once before an answer is sent, naming the option: the first
// answer stands, so it cannot be changed afterwards.
function Confirm({ n, text, d, onConfirm, onCancel }: { n: number; text: string; d: PersonDecision; onConfirm: () => void; onCancel: () => void }) {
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
      <h4 id={`${id}-title`} className="m-0 text-[15px] font-semibold text-ink">
        Decide option {n}?
      </h4>
      <p id={`${id}-text`} className="m-0 text-ink break-words">
        Answer decision {d.id} with option {n}: {text}. The first answer stands, and afm applies it to {d.tickets.join(", ")}.
      </p>
      <div className="flex flex-wrap gap-2">
        <Button ref={confirm} onClick={onConfirm}>
          Decide option {n}
        </Button>
        <Button variant="ghost" className="border border-line" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </div>
  );
}

// What each step of applying an answer did, in words.
const stepLabels: Record<string, string> = {
  criteria: "Criteria updated",
  kept: "Kept its work",
  sent_back: "Sent back to building",
  contract: "Contract version",
  lease: "Lease to extend a contract",
  resumed: "Resumed",
};

function Answered({ d, applies }: { d: PersonDecision; applies?: string }) {
  const chosen = d.options[(d.answer ?? 0) - 1] ?? "";
  const steps = d.applied ?? [];
  return (
    <div className="flex flex-col gap-2">
      <p role="status" className="m-0 rounded-xl border border-[#BBF7D0] bg-[#DCFCE7] p-3 text-[#166534] break-words">
        Decided by {d.answered_by ?? "a person"}: option {d.answer}, {chosen}
        {d.answered_at && (
          <>
            {" · "}
            <time dateTime={d.answered_at} className="font-mono text-xs">
              {new Date(d.answered_at).toLocaleString()}
            </time>
          </>
        )}
      </p>
      {d.note && <p className="m-0 break-words">Note: {d.note}</p>}
      {steps.length > 0 && (
        <ol aria-label="What afm did" className="m-0 flex list-none flex-col gap-1.5 p-0">
          {steps.map((s, i) => (
            <Step key={i} s={s} />
          ))}
        </ol>
      )}
      {d.applied_at ? (
        <span className="text-[13px] text-muted">
          Applied{" "}
          <time dateTime={d.applied_at} className="font-mono text-xs">
            {new Date(d.applied_at).toLocaleString()}
          </time>
        </span>
      ) : d.not_applied ? (
        <p role="alert" aria-label="Not applied" className="m-0 rounded-xl border border-[#FECACA] bg-[#FEF2F2] p-3 text-[#991B1B] break-words">
          {d.not_applied}
        </p>
      ) : (
        <span className="text-[13px] text-muted">
          {steps.length === 0 ? "afm has not applied it yet; it does at its next turn on these tickets." : "afm is still applying it."}
        </span>
      )}
      {applies && !d.applied_at && <span className="text-[13px] text-muted">{applies}</span>}
    </div>
  );
}

function Step({ s }: { s: AppliedStep }) {
  return (
    // min-w-0 on the row and the detail lets a long path in what afm did
    // wrap inside the card instead of running out of it.
    <li className="flex min-w-0 flex-wrap items-baseline gap-x-2">
      <span className="font-semibold">{stepLabels[s.step] ?? s.step}</span>
      <span className="min-w-0 wrap-anywhere">
        {" · "}
        <a href={ticketHref(s.ticket, s.run_id)} className="font-mono">
          {s.ticket}
        </a>
        : {s.detail}
      </span>
      <time dateTime={s.at} className="font-mono text-xs text-muted">
        {new Date(s.at).toLocaleString()}
      </time>
    </li>
  );
}
