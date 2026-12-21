import { useEffect, useRef, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { AgentSession, OutputItem } from "@/api/types";
import { Button } from "@/components/ui/button";
import { ScrollBody } from "@/components/ui/scroll-body";
import { cn } from "@/lib/utils";
import { clock, count, money, roleLabel } from "./format";
import type { CICheckRow, CIRound, FindingRow, Step, Tone } from "./model";

const dots: Record<Tone, string> = { plan: "#6366F1", build: "#4338CA", ok: "#16A34A", warn: "#EA580C", retry: "#64748B" };

export function Timeline({ steps }: { steps: Step[] }) {
  if (steps.length === 0) return <p className="m-0 px-6 py-5 text-muted">Nothing recorded yet.</p>;
  return (
    // Each list on the ticket card scrolls inside the card under its tabs,
    // so a long ticket does not grow the page.
    <ScrollBody label="Timeline steps" newest="bottom" maxHeight={640}>
      <ol aria-label="Timeline" className="m-0 flex list-none flex-col px-4 py-5 sm:px-6">
        {steps.map((s, i) => (
          <li key={`${s.at}-${i}`} className="flex min-w-0 gap-3.5">
            <time dateTime={s.at} className="flex-[0_0_44px] pt-0.5 font-mono text-xs text-muted">
              {clock(s.at)}
            </time>
            <span aria-hidden="true" className="flex flex-[0_0_14px] flex-col items-center">
              <span className="mt-[3px] size-3 rounded-full" style={{ background: dots[s.tone] }} />
              <span className="min-h-6 w-0.5 flex-1 bg-line" />
            </span>
            <span className="flex min-w-0 flex-col gap-0.5 pb-4">
              <span className="font-semibold wrap-anywhere">{s.title}</span>
              {s.detail && <span className="text-[13px] leading-snug wrap-anywhere text-muted">{s.detail}</span>}
            </span>
          </li>
        ))}
      </ol>
    </ScrollBody>
  );
}

export function Agents({ client, sessions, tick }: { client: ApiClient; sessions: AgentSession[]; tick: number }) {
  const [open, setOpen] = useState<string>();
  if (sessions.length === 0) return <p className="m-0 px-6 py-5 text-muted">No agent has worked on this ticket yet.</p>;
  const current = sessions.find((s) => s.session === open);
  return (
    <div className="flex flex-col gap-2.5 px-4 py-4 sm:px-5">
      {/* The sessions scroll on their own, and the output below them in its
          own body, so opening one does not scroll the other away. */}
      <ScrollBody label="Sessions" maxHeight={480}>
        <ul aria-label="Agent sessions" className="m-0 flex list-none flex-col gap-2.5 p-0">
          {sessions.map((s) => (
            <li key={s.session} className="min-w-0">
              <article
                aria-label={roleLabel(s.role)}
                className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-line px-4 py-3.5"
              >
                <span className="flex min-w-0 flex-col gap-0.5 wrap-anywhere">
                  <span className="font-semibold">{roleLabel(s.role)}</span>
                  <span className="text-[13px] text-muted">
                    {s.turns} turns · {money(s.usage.cost_usd)} · {count(s.usage.output_tokens)} output tokens
                  </span>
                </span>
                <Button
                  variant="ghost"
                  className="border border-[#D1D5DB] dark:border-line"
                  aria-expanded={open === s.session}
                  onClick={() => setOpen((o) => (o === s.session ? undefined : s.session))}
                >
                  {open === s.session ? "Hide output" : "View output"}
                </Button>
              </article>
            </li>
          ))}
        </ul>
      </ScrollBody>
      {current && <Output key={current.session} client={client} session={current} tick={tick} />}
    </div>
  );
}

// Output is a session's text and tool calls, read on from where it got to
// each time the ticket's agents do something.
function Output({ client, session, tick }: { client: ApiClient; session: AgentSession; tick: number }) {
  const [state, setState] = useState<{ items: OutputItem[]; error?: string }>({ items: [] });
  // next is the last item read; reads that overlap keep only what is new.
  const next = useRef(0);
  useEffect(() => {
    let live = true;
    client.agentOutput(session.session, next.current).then(
      (p) => {
        if (!live) return;
        const fresh = p.items.filter((i) => i.id > next.current);
        next.current = Math.max(next.current, p.next);
        setState((c) => ({ items: [...c.items, ...fresh] }));
      },
      (err: unknown) => live && setState((c) => ({ ...c, error: err instanceof Error ? err.message : String(err) })),
    );
    return () => {
      live = false;
    };
  }, [client, session.session, tick]);
  const name = `Output of ${roleLabel(session.role)}`;
  // The output follows its newest line while the person is at the bottom,
  // and keeps their place once they scroll up to read.
  return (
    <ScrollBody
      role="log"
      label={name}
      newest="bottom"
      maxHeight={520}
      className="flex flex-col gap-1.5 overflow-x-hidden rounded-xl bg-bar px-4 py-3.5 font-mono text-[12.5px] leading-relaxed text-[#E2E8F0]"
    >
      <span className="wrap-anywhere text-bar-muted">
        {roleLabel(session.role)} · {session.session} · started {clock(session.started_at)}
      </span>
      {state.items.map((i) => (
        <OutputLine key={i.id} item={i} />
      ))}
      {state.items.length === 0 && !state.error && <span className="text-bar-muted">No output recorded.</span>}
      {state.error && <span className="wrap-anywhere text-[#FDBA74]">Could not read the output: {state.error}</span>}
    </ScrollBody>
  );
}

function OutputLine({ item }: { item: OutputItem }) {
  if (item.kind === "tool_use") {
    return <span className={cn("wrap-anywhere", item.is_error ? "text-[#FDBA74]" : "text-[#FCD34D]")}>{toolLine(item)}</span>;
  }
  if (!item.text) return null;
  return <span className={cn("whitespace-pre-wrap wrap-anywhere", item.kind === "turn_end" && "text-[#86EFAC]")}>{item.text}</span>;
}

function toolLine(item: OutputItem): string {
  const input = (item.input ?? {}) as Record<string, unknown>;
  const s = (k: string) => (typeof input[k] === "string" ? (input[k] as string) : "");
  if (item.tool === "Bash" && s("command")) return `$ ${s("command")}`;
  const path = s("file_path") || s("notebook_path") || s("path") || s("pattern");
  if (path) return `${item.tool} ${path}`;
  const json = JSON.stringify(item.input ?? {});
  return `${item.tool ?? "tool"} ${json.length > 160 ? `${json.slice(0, 160)}…` : json}`;
}

export function CITable({ rounds }: { rounds: CIRound[] }) {
  if (rounds.length === 0) return <p className="m-0 px-6 py-5 text-muted">CI has not failed on this ticket's pull request.</p>;
  return (
    <ScrollBody label="CI rounds table" newest="bottom" maxHeight={560} className="overflow-x-auto">
      <table aria-label="CI rounds" className="w-full min-w-[620px] border-collapse">
        <thead>
          <tr className="bg-ground text-left text-xs text-muted">
            <th scope="col" className="px-5 py-2.5 font-semibold">
              Round
            </th>
            <th scope="col" className="px-3 py-2.5 font-semibold">
              Head
            </th>
            <th scope="col" className="px-3 py-2.5 font-semibold">
              Failed check
            </th>
            <th scope="col" className="px-5 py-2.5 font-semibold">
              What afm did
            </th>
          </tr>
        </thead>
        <tbody>
          {rounds.map((r, i) => (
            <tr key={i} className="border-t border-line">
              <td className="px-5 py-3">{r.round}</td>
              <td className="px-3 py-3 font-mono text-[13px] wrap-anywhere">{r.head}</td>
              <td className="px-3 py-3 wrap-anywhere">{r.checks}</td>
              <td className="px-5 py-3 wrap-anywhere text-muted">{r.action}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </ScrollBody>
  );
}

export function CIChecksTable({ checks }: { checks: CICheckRow[] }) {
  if (checks.length === 0) return null;
  return (
    <div className="overflow-x-auto border-b border-line">
      <table aria-label="CI checks" className="w-full min-w-[620px] border-collapse">
        <thead>
          <tr className="bg-ground text-left text-xs text-muted">
            <th scope="col" className="px-5 py-2.5 font-semibold">
              Check on the last verdict
            </th>
            <th scope="col" className="px-3 py-2.5 font-semibold">
              Result
            </th>
            <th scope="col" className="px-5 py-2.5 font-semibold">
              Counted
            </th>
          </tr>
        </thead>
        <tbody>
          {checks.map((c) => (
            <tr key={c.name} className="border-t border-line">
              <td className="px-5 py-3 wrap-anywhere">{c.name}</td>
              <td className="px-3 py-3">{c.result}</td>
              <td className="px-5 py-3 wrap-anywhere text-muted">{c.counted}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

const badges: Record<FindingRow["severity"], string> = {
  Blocking: "bg-[#FFEDD5] text-[#9A3412]",
  "Should fix": "bg-[#FEF9C3] text-[#854D0E]",
};

function statusClass(status: string) {
  if (status.startsWith("Fixed")) return "text-[#166534] dark:text-[#86EFAC]";
  if (status === "Open") return "text-[#9A3412] dark:text-[#FDBA74]";
  return "text-muted";
}

export function Findings({ rows }: { rows: FindingRow[] }) {
  if (rows.length === 0) return <p className="m-0 px-6 py-5 text-muted">No findings recorded.</p>;
  return (
    // Findings are kept by severity, not by time, so the browser keeps the
    // person's place as more arrive.
    <ScrollBody label="Findings list" maxHeight={640}>
      <ul aria-label="Findings" className="m-0 flex list-none flex-col gap-2.5 px-4 py-4 sm:px-5">
        {rows.map((f, i) => (
          <li key={i} className="flex min-w-0 flex-col gap-1.5 rounded-xl border border-line px-4 py-3.5">
            <span className="flex flex-wrap items-center gap-2">
              <span className={`rounded-md px-2 py-0.5 text-[11px] font-bold ${badges[f.severity]}`}>{f.severity}</span>
              <span className="text-xs text-muted">{f.source}</span>
              {f.where && <span className="min-w-0 font-mono text-xs wrap-anywhere text-muted">{f.where}</span>}
              <span className={`text-xs font-semibold ${statusClass(f.status)}`}>{f.status}</span>
            </span>
            <span className="leading-normal wrap-anywhere">{f.text}</span>
          </li>
        ))}
      </ul>
    </ScrollBody>
  );
}
