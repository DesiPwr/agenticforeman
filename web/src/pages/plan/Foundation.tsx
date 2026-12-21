import type { PlanView } from "@/api/types";
import { Card } from "@/components/ui/card";

// Foundation is the architect's proposal to split a foundation ticket out
// of a plan chained on shared new design: the plan's shape as
// planned and with the foundation side by side, the foundation's criteria,
// and the line each other ticket gains. Once the plan is approved it says
// what became of it. A long chain with no proposal says why it stands.
export function Foundation({ plan }: { plan: PlanView }) {
  const f = plan.foundation;
  if (!f) {
    if (!plan.chain_stands) return null;
    return (
      <Card className="py-3.5">
        <p className="m-0 text-muted">Its chain stands: {plan.chain_stands}</p>
      </Card>
    );
  }
  const heading =
    f.decision === "accepted"
      ? `Foundation ${f.key ?? ""} split out at approval`
      : f.decision === "declined"
        ? "Foundation declined at approval"
        : "Proposed foundation";
  return (
    <Card className="flex flex-col gap-3" aria-label="Proposed foundation">
      <h2 className="m-0 text-lg font-semibold">
        {heading}: {f.title}
      </h2>
      <p className="m-0 text-muted">{f.reason}</p>
      <div className="grid gap-3 sm:grid-cols-2">
        <div className="rounded-lg border border-line p-3">
          <p className="m-0 text-xs font-semibold uppercase text-muted">As planned</p>
          <p className="m-0 font-medium">{f.planned_text}</p>
        </div>
        <div className="rounded-lg border border-line p-3">
          <p className="m-0 text-xs font-semibold uppercase text-muted">With the foundation</p>
          <p className="m-0 font-medium">{f.with_split_text}</p>
        </div>
      </div>
      <div>
        <p className="m-0 font-medium">Its criteria</p>
        <ul className="m-0 pl-5">
          {f.criteria.map((c) => (
            <li key={c}>{c}</li>
          ))}
        </ul>
      </div>
      <p className="m-0">
        Each of <span className="font-mono">{f.tickets.join(", ")}</span> gains:{" "}
        <q>{f.builds_on.replaceAll("{foundation}", f.key ?? "the foundation")}</q>
      </p>
    </Card>
  );
}
