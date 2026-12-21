import type { ReactNode } from "react";
import type { HeldTicket, PlanReading, Report, TicketLine, Usage } from "@/api/types";
import { duration, memory, money, stateOf } from "@/board/board";
import { Section } from "@/components/ui/section";
import { cn } from "@/lib/utils";
import { ticketHref } from "@/routes";

const cell = "px-3 py-3 align-top";
const nsPerMs = 1_000_000;
const count = new Intl.NumberFormat("en-US");

// Group is one kind of thing that needs a person, with an item per ticket
// or question; each item is named by its key for a screen reader.
function Group({ id, title, children }: { id: string; title: string; children: ReactNode }) {
  return (
    <div className="border-t border-line px-4.5 py-3.5 first:border-t-0">
      <h3 id={id} className="m-0 mb-2 text-[13px] font-semibold text-muted">
        {title}
      </h3>
      <ul aria-labelledby={id} className="m-0 flex list-none flex-col gap-2 p-0">
        {children}
      </ul>
    </div>
  );
}

function Item({ name, children }: { name: string; children: ReactNode }) {
  return (
    <li aria-label={name} className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
      {children}
    </li>
  );
}

function TicketLink({ ticket, run }: { ticket: string; run: number }) {
  return (
    <a href={ticketHref(ticket, run)} className="font-mono font-medium">
      {ticket}
    </a>
  );
}

// opened is how long a pull request has been open; Go's zero time means
// its opening was never recorded.
function opened(at: string): string {
  const t = Date.parse(at);
  if (Number.isNaN(t) || t <= 0) return "";
  return `, open ${duration(Math.max(Date.now() - t, 0))}`;
}

function heldItems(held: HeldTicket[], run: number) {
  return held.map((h) => (
    <Item key={h.ticket} name={h.ticket}>
      <TicketLink ticket={h.ticket} run={run} />
      <span>{h.reason}</span>
      {(h.kept || h.ref) && <span className="w-full text-[13px] text-muted">Its work: {h.kept || `recovery ref ${h.ref}`}</span>}
    </Item>
  ));
}

// NeedsYou is what waits for a person, first on the page as in afm report.
export function NeedsYou({ report }: { report: Report }) {
  const run = report.run.id;
  const { ready = [], held = [], stalled = [], questions = [] } = report;
  const none = ready.length + held.length + stalled.length + questions.length === 0;
  return (
    <Section id="report-needs" title="Needs you">
      {none && <p className="m-0 px-4.5 py-3.5 text-muted">Nothing needs you.</p>}
      {ready.length > 0 && (
        <Group id="report-ready" title="Pull requests to merge">
          {ready.map((r) => (
            <Item key={r.ticket} name={r.ticket}>
              <TicketLink ticket={r.ticket} run={run} />
              <span>
                #{r.pr}, {r.ci ? `CI ${r.ci}` : "CI not read yet"}
                {opened(r.opened_at)}
              </span>
              <a href="#/needs" className="text-[13px]">
                Approve and merge from the inbox
              </a>
            </Item>
          ))}
        </Group>
      )}
      {held.length > 0 && (
        <Group id="report-held" title="Held">
          {heldItems(held, run)}
        </Group>
      )}
      {stalled.length > 0 && (
        <Group id="report-stalled" title="Stalled">
          {heldItems(stalled, run)}
        </Group>
      )}
      {questions.length > 0 && (
        <Group id="report-questions" title="Open questions">
          {questions.map((q) => (
            <Item key={q.id} name={q.from}>
              <span className="font-mono font-medium">{q.from}</span>
              <span>{q.body}</span>
              <span className="text-[13px] text-muted">#{q.id}</span>
            </Item>
          ))}
        </Group>
      )}
    </Section>
  );
}

const dash = (ok: boolean, s: string) => (ok ? s : "-");

// Lines is each ticket's line of the report, in a table that scrolls
// inside its card on a phone.
export function Lines({ report }: { report: Report }) {
  return (
    <Section id="report-tickets" title="Tickets">
      {report.lines.length === 0 ? (
        <p className="m-0 px-4.5 py-3.5 text-muted">No tickets.</p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full min-w-[720px] border-collapse">
            <thead>
              <tr className="text-left text-xs text-muted">
                {["Ticket", "State", "PR", "To PR", "Reviews", "CI rounds", "Cost", "Peak memory"].map((h) => (
                  <th key={h} className={cell}>
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {report.lines.map((l) => (
                <Line key={l.ticket} line={l} run={report.run.id} />
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Section>
  );
}

function Line({ line: l, run }: { line: TicketLine; run: number }) {
  const st = stateOf(l.state);
  return (
    <tr className="border-t border-line">
      <td className={cell}>
        <TicketLink ticket={l.ticket} run={run} />
        {l.title && <div>{l.title}</div>}
      </td>
      <td className={cell}>
        <span className={cn("rounded-full px-2.5 py-0.5 text-xs font-semibold whitespace-nowrap", st.badge)}>{st.label}</span>
      </td>
      <td className={cn(cell, "font-mono")}>{dash(Boolean(l.pr), `#${l.pr}`)}</td>
      <td className={cell}>{dash(l.time_to_pr > 0, duration(l.time_to_pr / nsPerMs))}</td>
      <td className={cell}>{l.review_rounds ?? 0}</td>
      <td className={cell}>{l.ci_rounds}</td>
      <td className={cell}>{money(l.cost_usd)}</td>
      <td className={cell}>{memory(l.peak_memory_bytes)}</td>
    </tr>
  );
}

// byRole sums the run's usage per role, dearest first.
function byRole(usage: Usage[]): { role: string; turns: number; cost: number }[] {
  const out = new Map<string, { role: string; turns: number; cost: number }>();
  for (const u of usage) {
    const role = u.role || "other";
    const r = out.get(role) ?? { role, turns: 0, cost: 0 };
    r.turns += u.turns;
    r.cost += u.cost_usd;
    out.set(role, r);
  }
  return [...out.values()].sort((a, b) => b.cost - a.cost);
}

export function SpendByRole({ usage }: { usage: Usage[] }) {
  const rows = byRole(usage);
  return (
    <Section id="report-roles" title="Spend by role" className="flex-[1_1_280px]">
      {rows.length === 0 ? (
        <p className="m-0 px-4.5 py-3.5 text-muted">No agent turns yet.</p>
      ) : (
        <table className="w-full border-collapse">
          <thead>
            <tr className="text-left text-xs text-muted">
              <th className={cell}>Role</th>
              <th className={cell}>Turns</th>
              <th className={cell}>Cost</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.role} className="border-t border-line">
                <td className={cell}>{r.role}</td>
                <td className={cell}>{r.turns}</td>
                <td className={cell}>{money(r.cost)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Section>
  );
}

const pct = (x: number) => `${Math.round(x * 100)}%`;

function planLine(start?: PlanReading, end?: PlanReading): string {
  if (!start || !end) return "No plan usage reported.";
  return `Plan usage ${pct(start.current)} at start, ${pct(end.current)} at end (weekly ${pct(start.weekly)} to ${pct(end.weekly)})`;
}

// Totals is the run's counts, tokens and plan usage, as afm report ends.
export function Totals({ report }: { report: Report }) {
  const states = Object.entries(report.states ?? {})
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([s, n]) => `${n} ${s}`);
  const u = report.total_usage;
  const facts = [
    `${report.tickets.length} tickets${states.length ? `: ${states.join(", ")}` : ""}`,
    report.events === undefined ? "" : `${count.format(report.events)} events`,
    `${money(u.cost_usd)} over ${count.format(u.turns)} agent turns (${count.format(u.input_tokens)} input, ${count.format(u.cache_write_tokens)} cache write, ${count.format(u.cache_read_tokens)} cache read, ${count.format(u.output_tokens)} output tokens)`,
    planLine(report.plan_start, report.plan_end),
  ].filter(Boolean);
  return (
    <Section id="report-totals" title="Totals" className="flex-[2_1_360px]">
      <ul className="m-0 flex list-none flex-col gap-2 px-4.5 py-3.5">
        {facts.map((f) => (
          <li key={f}>{f}</li>
        ))}
      </ul>
    </Section>
  );
}
