import type { ReactNode } from "react";
import type { PlannedTicket } from "@/api/types";
import { Card } from "@/components/ui/card";
import { Section } from "@/components/ui/section";
import { detail } from "../plan/Sections";

const roles: Record<string, string> = { foundation: "Foundation", consumer: "Consumer", independent: "Independent" };

// sources says where a ticket's criteria were found, as the API names it.
const sources: Record<string, string> = { description: "the ticket's description" };

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex gap-3 py-1.5">
      <dt className="w-32 shrink-0 text-muted">{label}</dt>
      {/* A long repo, project or surface name wraps inside the card. */}
      <dd className="m-0 min-w-0 wrap-anywhere">{children}</dd>
    </div>
  );
}

// PlannedView is a planned ticket as its run's plan sees it: its place in
// the build order, repository, role and size, the surfaces it produces and
// consumes with what it waits for, and its criteria.
export function PlannedView({ planned: p }: { planned: PlannedTicket }) {
  const surfaces = detail(p);
  return (
    <Section id="ticket-planned" title="In the plan">
      <dl className="m-0 px-4.5 py-3 text-[14px]">
        <Row label="Build order">{`${p.order} of ${p.of}`}</Row>
        <Row label="Repository">
          <span className="font-mono">{p.repo}</span>
        </Row>
        {p.project && <Row label="Project">{p.project}</Row>}
        <Row label="Role">{roles[p.role] ?? p.role}</Row>
        <Row label="Size">{p.size || "-"}</Row>
        <Row label="Surfaces">
          {surfaces.length === 0 ? (
            "None"
          ) : (
            <ul className="m-0 list-none p-0">
              {surfaces.map((d) => (
                <li key={d}>{d}</li>
              ))}
            </ul>
          )}
        </Row>
      </dl>
      <h3 id="ticket-planned-criteria" className="m-0 border-t border-line px-4.5 pt-3 text-[14px] font-semibold">
        Acceptance criteria
      </h3>
      {p.criteria.length === 0 ? (
        <p className="m-0 px-4.5 py-3 wrap-anywhere text-muted">No criteria shown: {p.criteria_reason ?? "the tracker gave none"}.</p>
      ) : (
        <>
          <ul aria-labelledby="ticket-planned-criteria" className="m-0 list-disc py-2 pr-4.5 pl-9">
            {p.criteria.map((c) => (
              <li key={c} className="min-w-0 wrap-anywhere">
                {c}
              </li>
            ))}
          </ul>
          {p.criteria_source && <p className="m-0 px-4.5 pb-3 text-[13px] wrap-anywhere text-muted">Read from {sources[p.criteria_source] ?? p.criteria_source}.</p>}
        </>
      )}
    </Section>
  );
}

// NotStarted stands where a built ticket's timeline does: no run has
// started building the ticket.
export function NotStarted() {
  return (
    <Card className="px-6 py-5">
      <p className="m-0 font-semibold">Not started</p>
      <p className="m-0 mt-1 text-[13px] text-muted">No run has started building this ticket, so it has no timeline, agents, CI or findings yet.</p>
    </Card>
  );
}
