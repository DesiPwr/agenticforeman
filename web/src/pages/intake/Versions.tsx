import { useEffect, useState, type ReactNode } from "react";
import type { ApiClient } from "@/api/client";
import type { Clause, IntakeDelta, IntakeDoc, Proposal } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Section } from "@/components/ui/section";
import { intakeHref } from "@/routes";
import { isLatest, message } from "./model";
import { StartIntake } from "./StartIntake";

const alert = "m-0 rounded-[14px] border border-[#FED7AA] bg-[#FFEDD5] p-4 text-[#9A3412]";

// Versions is what an intake's page says about the document's other
// versions: what a delta changed from the version before, and, on the
// latest version afm holds, starting the next one as a delta of it. A list
// that cannot be read offers neither, as a page with no versions would.
export function Versions({ client, id, epic, name }: { client: ApiClient; id: number; epic: string; name: string }) {
  const [docs, setDocs] = useState<IntakeDoc[]>([]);
  const [open, setOpen] = useState(false);

  useEffect(() => {
    client.intakes().then(setDocs, () => setDocs([]));
  }, [client]);

  const doc = docs.find((d) => d.id === id);
  return (
    <>
      {doc?.delta_from && <DeltaSummary client={client} id={id} />}
      {isLatest(docs, id) &&
        (open ? (
          <StartIntake client={client} docs={docs} initial={{ epic, of: name }} onStarted={(d) => (window.location.hash = intakeHref(d.id))} />
        ) : (
          <div>
            <Button type="button" onClick={() => setOpen(true)}>
              Upload a new version
            </Button>
          </div>
        ))}
    </>
  );
}

const kinds: Record<Proposal["kind"], string> = { edit: "Edit", ticket: "New ticket", remove: "Remove from" };

// short is a clause id as the page shows it: its requirement and sentence.
const short = (id?: string) => id?.replace(/^.*#/, "") ?? "";

// DeltaSummary is GET /intake/{id}/delta: the clauses changed, added and
// removed since the version compared with, what afm recommends for each, and
// the edits and new tickets proposed for them.
function DeltaSummary({ client, id }: { client: ApiClient; id: number }) {
  const [delta, setDelta] = useState<IntakeDelta>();
  const [error, setError] = useState<string>();

  useEffect(() => {
    client.intakeDelta(id).then(setDelta, (err: unknown) => setError(message(err)));
  }, [client, id]);

  if (error) {
    return (
      <p role="alert" className={alert}>
        What changed from the version before could not be read: {error}
      </p>
    );
  }
  if (!delta) return null;
  return (
    <Section id="intake-delta" title={`Changes from v${delta.from}`}>
      <div className="flex flex-col gap-4 px-4.5 py-3.5 text-sm">
        <p className="m-0">
          {delta.unchanged} {delta.unchanged === 1 ? "clause" : "clauses"} unchanged keep their ledger entries.
        </p>
        {delta.changed.length > 0 && (
          <Group title="Changed">
            {delta.changed.map((c) => (
              <li key={c.new.id}>
                <span className="font-mono">{short(c.new.id)}</span>
                <div className="text-muted">Was: {words(c.old)}</div>
                <div>Now: {words(c.new)}</div>
              </li>
            ))}
          </Group>
        )}
        {delta.added.length > 0 && <Clauses title="Added" clauses={delta.added} />}
        {delta.removed.length > 0 && <Clauses title="Removed" clauses={delta.removed} />}
        {delta.report.length > 0 && (
          <Group title="Recommended">
            {delta.report.map((r) => {
              const id = (r.new ?? r.old)?.id;
              return (
                <li key={id}>
                  <span className="font-mono">{short(id)}</span> {r.tickets.length > 0 ? r.tickets.join(", ") : "No ticket"}: {r.recommendation}, {r.why}
                </li>
              );
            })}
          </Group>
        )}
        {delta.proposals.length > 0 && (
          <div>
            <h3 className="m-0 mb-1 text-sm font-semibold">Proposed</h3>
            <ul aria-label="Proposed changes" className="m-0 flex list-none flex-col gap-1 p-0">
              {delta.proposals.map((p) => (
                <li key={p.id}>
                  {[kinds[p.kind], p.ticket].filter(Boolean).join(" ")} for {short(p.new_clause ?? p.old_clause)}
                  {p.state === "approved" && <span className="text-muted"> (approved)</span>}
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
    </Section>
  );
}

const words = (c: Clause) => (c.label ? `${c.label}: ${c.text}` : c.text);

function Clauses({ title, clauses }: { title: string; clauses: Clause[] }) {
  return (
    <Group title={title}>
      {clauses.map((c) => (
        <li key={c.id}>
          <span className="font-mono">{short(c.id)}</span> {words(c)}
        </li>
      ))}
    </Group>
  );
}

function Group({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div>
      <h3 className="m-0 mb-1 text-sm font-semibold">{title}</h3>
      <ul aria-label={title} className="m-0 flex list-none flex-col gap-2 p-0">
        {children}
      </ul>
    </div>
  );
}
