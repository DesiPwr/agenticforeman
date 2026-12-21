import { useId, useState, type FormEvent } from "react";
import type { ApiClient } from "@/api/client";
import type { Reach, Run, Ticket, TrackerTicket } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { ticketHref, type RunRef } from "@/routes";
import { roleLabel, stateOf } from "./format";
import { ResumeForm, resumable, resumeLabel } from "./Resume";
import { SendBackForm, sendBackable } from "./SendBack";

interface Props {
  client: ApiClient;
  runRef: RunRef;
  ticket: Ticket;
  tracker?: TrackerTicket;
  run?: Run;
}

const outline = "border border-[#D1D5DB] bg-card text-ink hover:bg-accent-soft dark:border-line";

export const prURL = (repo: string | undefined, pr: number | undefined) => (repo && pr ? `https://github.com/${repo}/pull/${pr}` : undefined);

// Header is the ticket's key, state, tracker status and title, its pull
// request, branch and merge commit, and what a person can do from here.
export function Header({ client, runRef, ticket, tracker, run }: Props) {
  const state = stateOf(ticket.state, Boolean(ticket.merge_commit));
  // The pull request is in the ticket's own repo, which in a run of
  // several repos need not be the run's.
  const repo = ticket.repo || ticket.planned?.repo || run?.repo;
  const pr = prURL(repo, ticket.pr);
  // A message is offered only while someone works on the ticket in this
  // run: afm refuses one nobody would read.
  const to = ticket.message && !ticket.message.reason ? ticket.message.to : undefined;
  const [writing, setWriting] = useState(false);
  const [resuming, setResuming] = useState(false);
  const [sending, setSending] = useState(false);
  // A planned ticket carries its plan's summary and tracker link, read
  // even when the page's own tracker call fails.
  const title = tracker?.title || ticket.planned?.summary || ticket.key;
  const trackerURL = tracker?.url || ticket.planned?.url;
  return (
    <Card className="flex flex-col gap-3.5 px-6 py-5" role="region" aria-label={ticket.key}>
      <div className="flex flex-wrap items-center gap-2.5">
        <span className="font-mono font-medium text-accent-ink">{ticket.key}</span>
        <span className={`rounded-full px-2.5 py-0.5 text-xs font-semibold ${state.className}`}>{state.label}</span>
        {tracker?.status && <span className="rounded-full bg-[#DBEAFE] px-2.5 py-0.5 text-xs font-semibold text-[#1E3A8A]">Tracker: {tracker.status}</span>}
      </div>
      <h1 className="m-0 max-w-[900px] text-[22px] leading-snug font-bold tracking-tight wrap-anywhere">{title}</h1>
      {tracker?.reason && <p className="m-0 text-[13px] wrap-anywhere text-muted">{tracker.reason}</p>}
      {ticket.state === "moved" && ticket.moved_to ? (
        <p className="m-0 text-[13px] wrap-anywhere">
          {movedText(ticket.moved_to, ticket.moved_state)}{" "}
          <a href={ticketHref(ticket.key, ticket.moved_to)}>Open it in run {ticket.moved_to}</a>
        </p>
      ) : null}
      <div className="flex flex-wrap gap-x-5 gap-y-2 text-[13px] text-muted">
        {ticket.pr ? (
          <span>
            Pull request{" "}
            {pr ? (
              <a href={pr} className="font-mono">
                #{ticket.pr}
              </a>
            ) : (
              <span className="font-mono text-ink">#{ticket.pr}</span>
            )}
          </span>
        ) : (
          !ticket.planned && <span>No pull request yet</span>
        )}
        {ticket.repo && (
          <span className="min-w-0 wrap-anywhere">
            Repo <span className="font-mono text-ink">{ticket.repo}</span>
          </span>
        )}
        {ticket.branch && (
          <span className="min-w-0 break-all">
            Branch <span className="font-mono text-ink">{ticket.branch}</span>
          </span>
        )}
        {ticket.merge_commit && (
          <span className="min-w-0 wrap-anywhere">
            Merged as <span className="font-mono text-ink">{ticket.merge_commit}</span>
          </span>
        )}
      </div>
      <div className="flex flex-wrap gap-2">
        {pr && (
          <Button asChild>
            <a href={pr} className="text-accent-on no-underline">
              {ticket.merge_commit ? "View merged pull request" : "Open pull request"}
            </a>
          </Button>
        )}
        {trackerURL && (
          <Button asChild variant="ghost" className={outline}>
            <a href={trackerURL} className="no-underline">
              Open in tracker
            </a>
          </Button>
        )}
        {to && (
          <Button variant="ghost" className={outline} aria-expanded={writing} onClick={() => setWriting((w) => !w)}>
            Message the builder
          </Button>
        )}
        {resumable(ticket) && (
          <Button variant="ghost" className={outline} aria-expanded={resuming} onClick={() => setResuming((r) => !r)}>
            {resumeLabel(ticket)}
          </Button>
        )}
        {sendBackable(ticket) && (
          <Button variant="ghost" className={outline} aria-expanded={sending} onClick={() => setSending((s) => !s)}>
            Send back to builder
          </Button>
        )}
      </div>
      {ticket.message && <p className="m-0 text-[13px] wrap-anywhere text-muted">{reachText(ticket.message)}</p>}
      {writing && to && <MessageForm client={client} runRef={runRef} to={to} />}
      {resuming && resumable(ticket) && <ResumeForm client={client} runRef={runRef} ticket={ticket} />}
      {sending && sendBackable(ticket) && <SendBackForm client={client} run={runRef} ticket={ticket.key} />}
    </Card>
  );
}

// movedText says which run a resume moved the ticket to, which holds it
// now, and its state there, as that run last recorded it.
function movedText(run: number, state?: string): string {
  if (!state) return `Moved to run ${run}, which has not started it yet.`;
  return `Moved to run ${run}, where it is ${stateOf(state, false).label.toLowerCase()}.`;
}

// reachText says who a message would reach, or why the page offers none.
// While QA or the reviewer works, the builder reads it only if the work
// goes back to it.
function reachText(r: Reach): string {
  if (r.reason) return `No message: ${r.reason}.`;
  if (!r.working || r.working === "builder") return `The builder is working: ${r.to} reads a message at its next step.`;
  return `${roleLabel(r.working)} is working: ${r.to} reads a message only if the work goes back to it.`;
}

// MessageForm sends the operator's message through POST
// /agents/{name}/messages, which the builder reads at its next turn.
function MessageForm({ client, runRef, to }: { client: ApiClient; runRef: RunRef; to: string }) {
  const id = useId();
  const [body, setBody] = useState("");
  const [sent, setSent] = useState<{ ok: boolean; text: string }>();
  const [busy, setBusy] = useState(false);
  async function send(e: FormEvent) {
    e.preventDefault();
    if (!body.trim()) return;
    setBusy(true);
    try {
      await client.say(to, body, runRef);
      setSent({ ok: true, text: `Sent to ${to}.` });
      setBody("");
    } catch (err) {
      setSent({ ok: false, text: `Not sent: ${err instanceof Error ? err.message : String(err)}` });
    } finally {
      setBusy(false);
    }
  }
  return (
    <form onSubmit={send} className="flex flex-col gap-2">
      <label htmlFor={id} className="text-[13px] font-semibold">
        Message to {to}
      </label>
      <textarea
        id={id}
        value={body}
        onChange={(e) => setBody(e.target.value)}
        rows={3}
        className="min-h-20 w-full rounded-lg border border-[#D1D5DB] bg-card p-3 text-ink focus-visible:outline-2 focus-visible:outline-accent dark:border-line"
      />
      <div className="flex flex-wrap items-center gap-3">
        <Button type="submit" disabled={busy || !body.trim()}>
          Send
        </Button>
        {sent &&
          (sent.ok ? (
            <span role="status" className="text-[13px] text-[#166534] dark:text-[#86EFAC]">
              {sent.text}
            </span>
          ) : (
            <span role="alert" className="text-[13px] text-[#9A3412] dark:text-[#FDBA74]">
              {sent.text}
            </span>
          ))}
      </div>
    </form>
  );
}
