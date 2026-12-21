import { useCallback, useEffect, useId, useRef, useState, type ReactNode } from "react";
import type { ApiClient } from "@/api/client";
import type { EpicMergeAll, EpicMerges, MergePR, MergeResult } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Section } from "@/components/ui/section";
import { SendBackForm } from "../ticket/SendBack";
import { message } from "./model";

const alert = "rounded-[14px] border border-[#FED7AA] bg-[#FFEDD5] p-4 text-[#9A3412]";

interface Props {
  client: ApiClient;
  epicKey: string;
  // onReady says how many pull requests are ready to merge, for the page's
  // needs me count; 0 when the server cannot list them.
  onReady: (n: number) => void;
  // onMerged is told after a merge, so the page reads the epic again.
  onMerged: () => void;
}

// prName names a pull request as a confirm asks about it: repo, number and
// title.
const prName = (p: MergePR) => `${p.repo} #${p.pr} "${p.title ?? p.ticket}"`;

// ReadyToMerge is every open afm pull request of the epic's tickets across
// its repos, in build order: CI, QA and review verdicts, should-fix
// findings, whether GitHub says it can merge, and what it waits on. A ready
// one has a Merge button, and Merge all ready merges every ready one; each
// asks to confirm first, and nothing merges without it. A server that
// cannot merge shows nothing.
export function ReadyToMerge({ client, epicKey, onReady, onMerged }: Props) {
  const [list, setList] = useState<EpicMerges>();
  const [asking, setAsking] = useState<MergePR | "all">();
  const [busy, setBusy] = useState(false);
  const [merged, setMerged] = useState<MergeResult[]>([]);
  const [error, setError] = useState<string>();
  // sending is the pull request whose send back form is open.
  const [sending, setSending] = useState<string>();

  const load = useCallback(
    () =>
      client.epicMerges(epicKey).then(
        (l) => {
          setList(l);
          onReady(l.ready);
        },
        () => {
          setList(undefined);
          onReady(0);
        },
      ),
    [client, epicKey, onReady],
  );
  useEffect(() => void load(), [load]);

  if (!list || (list.prs.length === 0 && !list.stopped?.length)) return null;
  const ready = list.prs.filter((p) => p.ready);

  async function run(call: () => Promise<MergeResult[] | EpicMergeAll>) {
    setBusy(true);
    setError(undefined);
    setMerged([]);
    try {
      const res = await call();
      if (Array.isArray(res)) setMerged(res);
      else {
        setMerged(res.merged);
        if (res.failed) setError(`Stopped at ${res.failed}: ${res.reason ?? "it did not merge"}${res.left.length ? `. Not tried: ${res.left.join(", ")}` : ""}`);
      }
    } catch (err) {
      setError(message(err));
    } finally {
      setBusy(false);
      setAsking(undefined);
      onMerged();
      await load();
    }
  }

  return (
    <Section id="epic-merges" title="Ready to merge">
      <div className="flex flex-col gap-3 px-4.5 py-3.5">
        {list.stopped?.map((s) => (
          <p key={s} role="alert" aria-label="Merging stopped" className={alert}>
            Merging stopped: {s}
          </p>
        ))}
        {list.repairs?.map((s) => (
          <p key={s} role="status" aria-label="Repair" className={alert}>
            {s}
          </p>
        ))}
        {list.stepped_out && list.stepped_out.length > 0 && (
          <div className="text-sm">
            <p className="m-0">Stepped out of the merge line: those behind them go ahead unless they build on them.</p>
            <ul aria-label="Stepped out of the merge line" className="m-0 pl-5">
              {list.stepped_out.map((s) => (
                <li key={s.ticket}>{`${s.ticket}${s.pr ? ` #${s.pr}` : ""}: ${s.why}`}</li>
              ))}
            </ul>
          </div>
        )}
        {ready.length > 0 && asking !== "all" && (
          <div>
            <Button disabled={busy} onClick={() => setAsking("all")}>
              Merge all ready ({ready.length})
            </Button>
          </div>
        )}
        {asking === "all" && (
          <Confirm
            title={`Merge ${ready.length} pull requests?`}
            action={`Merge ${ready.length} pull requests`}
            busy={busy}
            onConfirm={() => void run(() => client.mergeEpicReady(epicKey, ready.map((p) => p.ticket)))}
            onCancel={() => setAsking(undefined)}
          >
            <p className="m-0">One at a time in this order, each checked again first. afm stops at the first that does not merge.</p>
            <ol className="m-0 pl-5">
              {ready.map((p) => (
                <li key={p.ticket}>{`${prName(p)} (${p.ticket})`}</li>
              ))}
            </ol>
          </Confirm>
        )}
        {error && (
          <p role="alert" className={alert}>
            {error}
          </p>
        )}
        {merged.length > 0 && (
          <p role="status" aria-label="Merge result" className="m-0">
            {merged.map((m) => `Merged ${m.ticket} as ${m.commit}`).join(". ")}.
          </p>
        )}
      </div>
      <ul aria-label="Pull requests" className="m-0 flex list-none flex-col divide-y divide-line border-t border-line p-0">
        {list.prs.map((p) => (
          <li key={`${p.repo}-${p.pr}`} className="flex flex-col gap-1.5 px-4.5 py-3.5">
            <Row
              pr={p}
              busy={busy}
              sending={sending === p.ticket}
              onMerge={() => setAsking(p)}
              onSendBack={() => setSending((s) => (s === p.ticket ? undefined : p.ticket))}
            />
            {sending === p.ticket && <SendBackForm client={client} run={p.run_id} ticket={p.ticket} />}
            {asking !== "all" && asking?.ticket === p.ticket && (
              <Confirm
                title={`Merge ${p.ticket}?`}
                action={`Merge #${p.pr}`}
                busy={busy}
                onConfirm={() => void run(async () => [await client.mergeEpicPR(epicKey, p.ticket)])}
                onCancel={() => setAsking(undefined)}
              >
                <p className="m-0">
                  Merge {prName(p)} with the repo's own merge method, as you. afm checks it again first and refuses if anything changed.
                </p>
              </Confirm>
            )}
          </li>
        ))}
      </ul>
    </Section>
  );
}

interface RowProps {
  pr: MergePR;
  busy: boolean;
  sending: boolean;
  onMerge: () => void;
  onSendBack: () => void;
}

// Row is one pull request: its link and title, CI, verdicts, GitHub's
// say on merging, should-fix findings, and what it waits on, or Merge.
// Every one listed is open, so each can be sent back to its builder.
function Row({ pr, busy, sending, onMerge, onSendBack }: RowProps) {
  return (
    <>
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <span className="font-semibold">{pr.ticket}</span>
        {pr.url ? (
          <a href={pr.url} target="_blank" rel="noreferrer">
            {pr.repo} #{pr.pr}
          </a>
        ) : (
          <span>
            {pr.repo} #{pr.pr}
          </span>
        )}
        {pr.title && <span className="text-muted">{pr.title}</span>}
        {pr.fixes_red && (
          <span
            title="Its CI passed where main fails, so it may merge while main is red"
            className="rounded-full bg-[#DCFCE7] px-2 text-sm text-[#166534]"
          >
            Fixes red main
          </span>
        )}
        <span className="ml-auto flex gap-2">
          <Button
            variant="ghost"
            className="border border-line"
            aria-expanded={sending}
            aria-label={`Send ${pr.ticket} back to builder`}
            onClick={onSendBack}
          >
            Send back to builder
          </Button>
          {pr.ready && (
            <Button disabled={busy} aria-label={`Merge ${pr.ticket}`} onClick={onMerge}>
              Merge
            </Button>
          )}
        </span>
      </div>
      <p className="m-0 flex flex-wrap gap-x-3 text-sm text-muted">
        <span>CI {pr.ci}</span>
        <span>QA {pr.qa ?? "not run"}</span>
        <span>Review {pr.review ?? "not run"}</span>
        <span>GitHub: {pr.mergeable ? "mergeable" : `not mergeable${pr.merge_state ? ` (${pr.merge_state})` : ""}`}</span>
        {pr.line && <span>Merge line: {pr.line}</span>}
      </p>
      {pr.should_fix.length > 0 && (
        <ul aria-label={`Should-fix findings of ${pr.ticket}`} className="m-0 pl-5 text-sm">
          {pr.should_fix.map((f) => (
            <li key={f}>Should fix: {f}</li>
          ))}
        </ul>
      )}
      {!pr.ready && pr.waits.length > 0 && <p className="m-0 text-sm">Waits on: {pr.waits.join("; ")}</p>}
      {!pr.ready && pr.doing && <p className="m-0 text-sm">afm is doing: {pr.doing}</p>}
    </>
  );
}

interface ConfirmProps {
  title: string;
  action: string;
  busy: boolean;
  onConfirm: () => void;
  onCancel: () => void;
  children: ReactNode;
}

// Confirm asks before a merge. A merge cannot be taken back, so nothing
// merges until the person says so.
function Confirm({ title, action, busy, onConfirm, onCancel, children }: ConfirmProps) {
  const id = useId();
  const confirm = useRef<HTMLButtonElement>(null);
  useEffect(() => confirm.current?.focus(), []);
  return (
    <div
      role="alertdialog"
      aria-labelledby={`${id}-title`}
      onKeyDown={(e) => e.key === "Escape" && onCancel()}
      className="flex flex-col gap-3 rounded-xl border border-accent bg-accent-soft p-4 text-ink"
    >
      <h3 id={`${id}-title`} className="m-0 text-[15px] font-semibold">
        {title}
      </h3>
      {children}
      <div className="flex flex-wrap gap-2">
        <Button ref={confirm} disabled={busy} onClick={onConfirm}>
          {action}
        </Button>
        <Button variant="ghost" className="border border-line" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </div>
  );
}
