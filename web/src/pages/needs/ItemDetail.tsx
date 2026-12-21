import { useEffect, useId, useRef, useState } from "react";
import type { ApiClient } from "@/api/client";
import { setupFix } from "@/api/setup";
import type { FeedItem, FeedOption } from "@/api/types";
import { Button } from "@/components/ui/button";
import { alertClass, fieldClass } from "@/pages/projects/fields";
import { intakeHref, setupHref } from "@/routes";
import { useOpenTicket } from "@/shell/TicketPanel";
import { plural } from "./format";
import { MachineJoin } from "./MachineJoin";
import { parallelismOf, type Parallelism } from "./plan";

interface Props {
  item: FeedItem;
  // options are what it offers: the feed's, plus any the screen adds.
  options: FeedOption[];
  client: ApiClient;
  local: boolean;
  // remoteUi is the UI of the item's server when it is another one.
  remoteUi?: string;
  // act takes an option with the typed text, and answers why it failed,
  // or nothing when it was taken.
  act: (o: FeedOption, text: string) => Promise<string | undefined>;
  onPlan: () => void;
}

// toAgent are the kinds whose typed answer goes to the agent that asked.
const toAgent = new Set(["decision", "question", "message"]);

// ItemDetail is an item opened in place: its details, its links, a plan's
// parallelism, the box for a typed answer, and its options. An option that
// cannot be undone is confirmed first.
export function ItemDetail({ item, options, client, local, remoteUi, act, onPlan }: Props) {
  const id = useId();
  const [text, setText] = useState("");
  const [error, setError] = useState<string>();
  const [confirm, setConfirm] = useState<FeedOption>();
  const [busy, setBusy] = useState(false);

  async function take(o: FeedOption) {
    setConfirm(undefined);
    setBusy(true);
    const failed = await act(o, o.text === "" ? "" : text.trim());
    setBusy(false);
    setError(failed);
  }

  function choose(o: FeedOption) {
    if (o.text === "required" && !text.trim()) {
      setError(`Write your answer first: ${o.label} needs it.`);
      return;
    }
    setError(undefined);
    if (!o.undo) setConfirm(o);
    else void take(o);
  }

  if (item.kind === "machine_join") {
    return (
      <section aria-label={`Details: ${item.title}`} className="flex flex-col gap-3 border-t border-line px-4 py-4">
        <pre className="m-0 font-sans text-sm whitespace-pre-wrap text-ink">{item.details}</pre>
        <MachineJoin item={item} client={client} local={local} act={act} />
      </section>
    );
  }

  return (
    <section aria-label={`Details: ${item.title}`} className="flex flex-col gap-3 border-t border-line px-4 py-4">
      {item.details && item.details !== item.title && <pre className="m-0 font-sans text-sm whitespace-pre-wrap text-ink">{item.details}</pre>}
      <Links item={item} local={local} />
      {item.kind === "plan" && <PlanShape item={item} client={client} local={local} onPlan={onPlan} />}
      {(item.typed || options.some((o) => o.text !== "")) && (
        <div className="flex flex-col gap-1">
          <label htmlFor={`${id}-text`} className="text-sm font-semibold">
            {toAgent.has(item.kind) ? "Your answer, sent to the agent that asked" : "Your answer"}
          </label>
          <textarea
            id={`${id}-text`}
            value={text}
            rows={2}
            onChange={(e) => setText(e.target.value)}
            className={`${fieldClass} py-2 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent`}
          />
        </div>
      )}
      {options.length === 0 ? (
        <SetupFixLink item={item} local={local} remoteUi={remoteUi} />
      ) : (
        <div className="flex flex-wrap gap-2">
          {options.map((o) => (
            <Button
              key={o.id}
              variant={o.recommended ? "default" : "ghost"}
              className={o.recommended ? "" : "border border-line"}
              aria-label={o.recommended ? `${o.label}, recommended` : undefined}
              disabled={busy}
              onClick={() => choose(o)}
            >
              {o.label}
            </Button>
          ))}
        </div>
      )}
      {options
        .filter((o) => o.recommended && o.why)
        .map((o) => (
          <p key={o.id} className="m-0 text-sm text-muted">
            Recommended: {o.why}
          </p>
        ))}
      {confirm && <Confirm item={item} option={confirm} onConfirm={() => void take(confirm)} onCancel={() => setConfirm(undefined)} />}
      {error && (
        <p role="alert" className={alertClass}>
          {error}
        </p>
      )}
    </section>
  );
}

// SetupFixLink is, for a setting that blocks work, the button that opens
// the part of Setup fixing it: this server's Setup for its own
// items and for a named server that does not answer, which only this
// server's Servers section changes; another server's own Setup for its
// items. Anything else is taken on its page or in Setup.
function SetupFixLink({ item, local, remoteUi }: { item: FeedItem; local: boolean; remoteUi?: string }) {
  const fix = setupFix(item);
  const here = local || item.id === `connection:${item.server}`;
  const base = here ? "" : remoteUi;
  if (!fix || base === undefined) return <p className="m-0 text-sm text-muted">Nothing to do here: its page or Setup takes it.</p>;
  return (
    <div>
      <a
        href={base + setupHref(fix.section, fix.repo)}
        {...(here ? {} : { target: "_blank", rel: "noreferrer" })}
        className="inline-flex min-h-10 items-center rounded-lg bg-accent px-4 text-sm font-semibold text-accent-on hover:bg-accent-strong"
      >
        {here ? fix.label : `${fix.label} on ${item.server}`}
      </a>
    </div>
  );
}

// intakeOf is the intake a document item is about. The operator feed (v1,
// frozen) carries no intake id, so it is read from the line afm writes for
// a version taken in: "... taken in as intake 12 ...".
export function intakeOf(item: FeedItem): number | undefined {
  if (item.kind !== "document") return undefined;
  const m = /\bas intake (\d+)\b/.exec(`${item.title}\n${item.details}`);
  return m ? Number(m[1]) : undefined;
}

// Links are where an item is taken further in place: its ticket in the
// side panel, a document's version with its changed clauses and drafts,
// and its pull request or page.
function Links({ item, local }: { item: FeedItem; local: boolean }) {
  const open = useOpenTicket();
  const intake = intakeOf(item);
  if (!item.url && !item.ticket && !intake) return null;
  const server = local ? "" : item.server;
  return (
    <p className="m-0 flex flex-wrap gap-3 text-sm">
      {item.ticket && (
        <Button variant="ghost" className="border border-line" onClick={() => open({ key: item.ticket ?? "", run: item.run ?? "latest", server })}>
          Open {item.ticket}
        </Button>
      )}
      {intake && (
        <a href={intakeHref(intake, server || undefined)} className="inline-flex min-h-10 items-center">
          Review its changes and drafts
        </a>
      )}
      {item.url && (
        <a href={item.url} target="_blank" rel="noreferrer">
          {item.pr ? `Pull request #${item.pr}` : "Its page"}
        </a>
      )}
    </p>
  );
}

// PlanShape is how much of a plan builds at once, so a person approves it
// knowing; the full plan opens in a side panel, read from the server that
// holds it.
function PlanShape({ item, client, local, onPlan }: { item: FeedItem; client: ApiClient; local: boolean; onPlan: () => void }) {
  const [p, setP] = useState<Parallelism>();
  const [failed, setFailed] = useState<string>();
  useEffect(() => {
    if (!item.run) return;
    const run = item.run;
    const read = async () => (local ? client : client.on(item.server)).runPlan(run);
    read().then(
      (v) => setP(parallelismOf(v)),
      (err: unknown) => setFailed(err instanceof Error ? err.message : String(err)),
    );
  }, [client, local, item.run, item.server]);
  return (
    <div className="flex flex-col gap-2 text-sm">
      {failed && <p className="m-0 text-muted">Its parallelism could not be read: {failed}</p>}
      {p && (
        <ul aria-label="How the plan builds" className="m-0 flex list-none flex-col gap-1 p-0">
          <li>
            {plural(p.tickets, "ticket", "tickets")}, up to {p.peak} build at once
          </li>
          <li>
            Longest chain: {plural(p.chain.length, "ticket", "tickets")}
            {p.chain.length > 0 && ` (${p.chain.join(", ")})`}
          </li>
          <li>
            Expected peak of builders: {p.peak}
            {p.builders ? ` of ${p.builders}` : ""}
          </li>
        </ul>
      )}
      <p className="m-0 text-muted">Plans always wait for your approval.</p>
      <div>
        <Button variant="ghost" className="border border-line" onClick={onPlan}>
          {local ? "Open the full plan" : `Open the full plan on ${item.server}`}
        </Button>
      </div>
    </div>
  );
}

// Confirm asks before an option that cannot be undone, such as a merge.
function Confirm({ item, option, onConfirm, onCancel }: { item: FeedItem; option: FeedOption; onConfirm: () => void; onCancel: () => void }) {
  const id = useId();
  const button = useRef<HTMLButtonElement>(null);
  useEffect(() => button.current?.focus(), []);
  return (
    <div
      role="alertdialog"
      aria-labelledby={`${id}-title`}
      aria-describedby={`${id}-text`}
      onKeyDown={(e) => e.key === "Escape" && onCancel()}
      className="flex flex-col gap-3 rounded-xl border border-accent bg-accent-soft p-4"
    >
      <h3 id={`${id}-title`} className="m-0 text-[15px] font-semibold">
        {item.title}?
      </h3>
      <p id={`${id}-text`} className="m-0">
        {option.label}. This cannot be undone.
        {(item.kind === "merge" || item.kind === "circular") && " afm checks its approval, checks and merge order first, and refuses if any is not met."}
      </p>
      <div className="flex flex-wrap gap-2">
        <Button ref={button} onClick={onConfirm}>
          Confirm {option.label}
        </Button>
        <Button variant="ghost" className="border border-line" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </div>
  );
}
