import type { PlanDecision, PlanStep, PlanSurface, PlanTicket, PlanView } from "@/api/types";
import { Section } from "@/components/ui/section";
import { cn } from "@/lib/utils";
import { ticketHref } from "@/routes";

const cell = "px-3 py-3 align-top";

const roles: Record<string, string> = { foundation: "Foundation", consumer: "Consumer", independent: "Independent" };

type Surfaces = Pick<PlanTicket, "produces" | "consumes" | "waits_for_contracts" | "builds_on" | "waits_for_tickets" | "builds_on_base" | "waits">;

// detail is what a ticket produces and consumes, and what it waits for. The
// ticket page of a planned ticket says it the same way. The server says
// each wait in plain words (waits); a server from before it did not, so its
// waits are put together here.
export function detail(t: Surfaces): string[] {
  const out: string[] = [];
  if (t.produces.length) out.push(`Produces ${t.produces.join(", ")}`);
  if (t.consumes.length) out.push(`Consumes ${t.consumes.join(", ")}`);
  if (t.builds_on.length) out.push(`Builds on ${t.builds_on.join(", ")}`);
  if (t.waits) {
    out.push(...t.waits);
  } else {
    for (const s of t.waits_for_contracts) out.push(`Waits for the ${s} contract`);
    if (t.waits_for_tickets.length) out.push(`Waits for ${t.waits_for_tickets.join(", ")} to merge`);
  }
  if (t.builds_on_base.length) out.push(`Builds against ${t.builds_on_base.join(", ")} as on the base branch`);
  return out;
}

// onMove builds a ticket in another of the run's repos; set only while the
// plan waits and the run holds several repos.
type Move = (ticket: string, repo: string) => void;

// RepoPicker is the repo a ticket is built in, as a choice of the run's
// repos when it may still be moved.
function RepoPicker({ ticket, repo, repos, onMove }: { ticket: string; repo?: string; repos: string[]; onMove?: Move }) {
  if (!onMove) return <span className="font-mono text-[13px]">{repo || "-"}</span>;
  return (
    <select
      aria-label={`Repo of ${ticket}`}
      value={repo ?? ""}
      onChange={(e) => onMove(ticket, e.target.value)}
      className="rounded-lg border border-line bg-card px-2 py-1 font-mono text-[13px] text-ink"
    >
      {!repo && <option value="">Pick a repo</option>}
      {repos.map((r) => (
        <option key={r} value={r}>
          {r}
        </option>
      ))}
    </select>
  );
}

export function Tickets({ plan, onMove }: { plan: PlanView; onMove?: Move }) {
  const repos = plan.repos ?? [];
  const multi = repos.length > 1;
  return (
    <Section id="plan-tickets" title="Tickets in build order">
      {plan.tickets.length === 0 ? (
        <p className="m-0 px-4.5 py-3.5 text-muted">No tickets.</p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full min-w-[640px] border-collapse">
            <thead>
              <tr className="text-left text-xs text-muted">
                <th className={cell}>#</th>
                <th className={cell}>Ticket</th>
                {multi && <th className={cell}>Repo</th>}
                <th className={cell}>Role</th>
                <th className={cell}>Size</th>
                <th className={cell}>Surfaces</th>
              </tr>
            </thead>
            <tbody>
              {plan.tickets.map((t, i) => (
                <tr key={t.key} className="border-t border-line">
                  <td className={cn(cell, "text-muted")}>{i + 1}</td>
                  <td className={cell}>
                    <a href={ticketHref(t.key, plan.run.id)} className="font-mono font-medium">
                      {t.key}
                    </a>
                    {t.title && <div>{t.title}</div>}
                    {t.project && <div className="text-xs text-muted">Project {t.project}</div>}
                  </td>
                  {multi && (
                    <td className={cell}>
                      <RepoPicker ticket={t.key} repo={t.repo} repos={repos} onMove={onMove} />
                      {t.repo_why && <div className="text-xs text-muted">{t.repo_why}</div>}
                    </td>
                  )}
                  <td className={cell}>
                    {roles[t.role] ?? t.role}
                    <div className="text-xs text-muted">{t.ready ? "Ready" : "Waiting"}</div>
                  </td>
                  <td className={cell}>{t.size || "-"}</td>
                  <td className={cell}>
                    <ul className="m-0 list-none p-0">
                      {detail(t).map((d) => (
                        <li key={d}>{d}</li>
                      ))}
                    </ul>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Section>
  );
}

// BuilderAllow is the commands the plan adds to the builder's, approved
// with it, each risky one marked with why. A plan that adds none shows
// nothing.
export function BuilderAllow({ run }: { run: PlanView["run"] }) {
  const allow = run.builder_allow ?? [];
  if (allow.length === 0) return null;
  return (
    <Section id="plan-builder-allow" title="Builders may also run">
      <ul className="m-0 list-none divide-y divide-line p-0">
        {allow.map((p) => {
          const risk = run.builder_risks?.[p];
          return (
            <li key={p} className="px-4.5 py-3">
              <span className="font-mono font-medium">{p}</span>
              {risk && <span className="ml-2 rounded-full bg-[#FFEDD5] px-2.5 py-0.5 text-xs font-semibold text-[#9A3412]">Risky: {risk}</span>}
            </li>
          );
        })}
      </ul>
      {Object.keys(run.builder_risks ?? {}).length > 0 && (
        <p className="m-0 px-4.5 pb-3 text-[13px] text-muted">The run must give each of these again on afm run with --builder-allow.</p>
      )}
    </Section>
  );
}

// BuilderDeny is the commands each repo's pack recipe refuses its builders
// and QA in every run. A plan whose repos refuse none shows nothing.
export function BuilderDeny({ plan }: { plan: PlanView }) {
  const deny = plan.builder_deny ?? {};
  const repos = Object.keys(deny).filter((r) => (deny[r] ?? []).length > 0);
  if (repos.length === 0) return null;
  return (
    <Section id="plan-builder-deny" title="Builders and QA may never run">
      <ul className="m-0 list-none divide-y divide-line p-0">
        {repos.map((r) => (
          <li key={r} className="px-4.5 py-3">
            <span className="font-medium">{r}</span>: <span className="font-mono">{(deny[r] ?? []).join(", ")}</span>
          </li>
        ))}
      </ul>
    </Section>
  );
}

// RepoSources is the kept project each of the run's repos takes its
// options from, as the plan recorded them; a plan that recorded none
// shows nothing.
export function RepoSources({ plan }: { plan: PlanView }) {
  const from = plan.repo_projects ?? {};
  const repos = (plan.repos ?? []).filter((r) => from[r]);
  if (repos.length === 0) return null;
  return (
    <Section id="plan-repo-sources" title="Repos">
      <ul aria-label="Options from" className="m-0 list-none divide-y divide-line p-0">
        {repos.map((r) => (
          <li key={r} className="px-4.5 py-3">
            {r}: project {from[r]}
          </li>
        ))}
      </ul>
    </Section>
  );
}

export function ConflictSets({ sets }: { sets: PlanView["conflict_sets"] }) {
  return (
    <Section id="plan-conflicts" title="Conflict sets" className="flex-[1_1_320px]">
      <p className="m-0 px-4.5 pt-3 text-[13px] text-muted">Tickets in one set are never built at the same time.</p>
      <List empty="None." items={sets.map((s) => ({ key: s.surface, head: s.surface, text: s.tickets.join(", ") }))} />
    </Section>
  );
}

// ContractCycles flags the loops of tickets that write contracts for each
// other, each saying which ticket afm starts first; none shows nothing.
export function ContractCycles({ cycles = [] }: { cycles?: PlanView["contract_cycles"] }) {
  if (cycles.length === 0) return null;
  return (
    <Section id="plan-contract-cycles" title="Contract cycles">
      <p className="m-0 px-4.5 pt-3 text-[13px] text-muted">
        afm starts the ticket named in each first; it writes its own contract, which the others wait for. Split one ticket of
        each before building to avoid the wait.
      </p>
      <List empty="None." items={cycles.map((c) => ({ key: c, head: c.split(": ")[0] ?? c, text: c.split(": ").slice(1).join(": ") }))} />
    </Section>
  );
}

// OrderLinks lists the tracker blocks links afm wrote for the order the
// plan infers, and each order a tracker link runs against, which afm left
// as it is; a plan that wrote none shows nothing.
export function OrderLinks({ plan }: { plan: PlanView }) {
  const links = plan.order_links ?? [];
  const disagrees = plan.order_disagrees ?? [];
  if (links.length === 0 && disagrees.length === 0) return null;
  return (
    <Section id="plan-order-links" title="Tracker links for the order">
      <p className="m-0 px-4.5 pt-3 text-[13px] text-muted">
        afm wrote each order the plan infers as a blocks link in the tracker, so the team sees it there.
      </p>
      <List
        empty="None written."
        items={[
          ...links.map((l) => ({ key: l.link, head: l.link, text: l.error ? `not written (${l.error}); ${l.why}` : l.why })),
          ...disagrees.map((d) => ({ key: d, head: "Disagrees", text: d })),
        ]}
      />
    </Section>
  );
}

// LeftOut is, for a plan of picked tickets, what was picked and each one
// not planned with why. A project's plan shows nothing.
export function LeftOut({ plan }: { plan: PlanView }) {
  const picked = plan.picked ?? [];
  if (picked.length === 0) return null;
  const left = plan.left_out ?? [];
  return (
    <Section id="plan-left-out" title="Left out of the picked tickets">
      <p className="m-0 px-4.5 pt-3 text-[13px] text-muted">Picked: {picked.join(", ")}</p>
      <List empty="None: every picked ticket is planned." items={left.map((h) => ({ key: h.ticket, head: h.ticket, text: h.reason }))} />
    </Section>
  );
}

// Held is the tickets held for a person. While the plan waits in a run of
// several repos, picking a held ticket's repo plans it there.
export function Held({ held, repos = [], onMove }: { held: PlanView["held"]; repos?: string[]; onMove?: Move }) {
  if (!onMove || repos.length < 2 || held.length === 0) {
    return (
      <Section id="plan-held" title="Held for a person" className="flex-[1_1_320px]">
        <List empty="None." items={held.map((h) => ({ key: h.ticket, head: h.ticket, text: h.reason }))} />
      </Section>
    );
  }
  return (
    <Section id="plan-held" title="Held for a person" className="flex-[1_1_320px]">
      <ul className="m-0 list-none divide-y divide-line p-0">
        {held.map((h) => (
          <li key={h.ticket} className="flex flex-col gap-2 px-4.5 py-3">
            <span>
              <span className="font-mono font-medium">{h.ticket}</span>: {h.reason}
            </span>
            <RepoPicker ticket={h.ticket} repos={repos} onMove={onMove} />
          </li>
        ))}
      </ul>
    </Section>
  );
}

function List({ items, empty }: { items: { key: string; head: string; text: string }[]; empty: string }) {
  if (items.length === 0) return <p className="m-0 px-4.5 py-3.5 text-muted">{empty}</p>;
  return (
    <ul className="m-0 list-none divide-y divide-line p-0">
      {items.map((it) => (
        <li key={it.key} className="px-4.5 py-3">
          <span className="font-mono font-medium">{it.head}</span>: {it.text}
        </li>
      ))}
    </ul>
  );
}

// Plans saved before maps were kept per epic name no file.
const origins: Record<string, (path: string) => string> = {
  file: (path) => `From the surface map kept for these tickets, ${path}.`,
  architect: (path) => `Proposed by the architect for this plan, and kept in ${path}.`,
};

export function SurfaceMap({ surfaces, from, path }: { surfaces: PlanSurface[]; from?: string; path?: string }) {
  const origin = from && origins[from] ? origins[from](path || ".afm/surfaces.toml") : from;
  return (
    <Section id="plan-surfaces" title="Surface map">
      {origin && <p className="m-0 px-4.5 pt-3 text-[13px] text-muted">{origin}</p>}
      {surfaces.length === 0 ? (
        <p className="m-0 px-4.5 py-3.5 text-muted">No surfaces.</p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full min-w-[560px] border-collapse">
            <thead>
              <tr className="text-left text-xs text-muted">
                <th className={cell}>Surface</th>
                <th className={cell}>Paths</th>
                <th className={cell}>Contract</th>
                <th className={cell}>Owner</th>
              </tr>
            </thead>
            <tbody>
              {surfaces.map((s) => (
                <tr key={s.name} className="border-t border-line">
                  <td className={cell}>
                    <span className="font-mono font-medium">{s.name}</span>
                    {s.additive && <div className="text-xs text-muted">Additive</div>}
                  </td>
                  <td className={cn(cell, "font-mono text-[13px] break-all")}>{s.paths.join(", ")}</td>
                  <td className={cn(cell, "font-mono text-[13px]")}>{s.contract || "-"}</td>
                  <td className={cn(cell, "font-mono text-[13px]")}>{s.owner || "-"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Section>
  );
}

const stepTitles: Record<string, string> = {
  plan_approved: "Approved",
  plan_rejected: "Rejected",
  plan_superseded: "Plan superseded",
};

// Timeline is what happened to the plan, oldest first: who approved or
// rejected it, and when it was superseded: by a later plan, its age or a
// person dismissing it.
export function Timeline({ steps }: { steps: PlanStep[] }) {
  const at = (iso: string) => new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(new Date(iso));
  return (
    <Section id="plan-timeline" title="Timeline">
      {steps.length === 0 ? (
        <p className="m-0 px-4.5 py-3.5 text-muted">Nothing yet.</p>
      ) : (
        <ol className="m-0 list-none divide-y divide-line p-0">
          {steps.map((s) => (
            <li key={`${s.kind}-${s.at}`} className="flex flex-col gap-1 px-4.5 py-3.5">
              <span className="font-semibold">
                {stepTitles[s.kind] ?? s.kind}: {s.text}
              </span>
              <span className="text-[13px] text-muted">{at(s.at)}</span>
            </li>
          ))}
        </ol>
      )}
    </Section>
  );
}

export function Decisions({ decisions }: { decisions: PlanDecision[] }) {
  return (
    <Section id="plan-decisions" title="Architect decisions">
      {decisions.length === 0 ? (
        <p className="m-0 px-4.5 py-3.5 text-muted">None.</p>
      ) : (
        <ol className="m-0 list-none divide-y divide-line p-0">
          {decisions.map((d, i) => (
            <li key={d.id} className="flex flex-col gap-1 px-4.5 py-3.5">
              <span className="font-semibold">
                {i + 1}. {d.question}
              </span>
              <span>Decided: {d.answer}</span>
              <span className="text-muted">Why: {d.reason}</span>
              {d.tickets.length > 0 && <span className="text-[13px] text-muted">Affects {d.tickets.join(", ")}</span>}
            </li>
          ))}
        </ol>
      )}
    </Section>
  );
}
