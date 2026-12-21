import { useId, type ReactNode } from "react";
import { Card } from "@/components/ui/card";
import { cn } from "@/lib/utils";
import { money, roleLabel } from "./format";
import type { Fact } from "./model";

// The cost bar's colours, one per role in order; each is decorative, as
// the list beside it names every role and amount.
const swatches = ["#4338CA", "#0EA5E9", "#F59E0B", "#10B981", "#EC4899"];

function Panel({ title, children, className }: { title: string; children: ReactNode; className?: string }) {
  const id = useId();
  return (
    <Card className={cn("flex flex-col gap-3 px-[18px] py-4", className)} role="region" aria-labelledby={id}>
      <h2 id={id} className="m-0 text-[15px] font-semibold">
        {title}
      </h2>
      {children}
    </Card>
  );
}

export function Cost({ cost }: { cost: { total: number; roles: { role: string; cost: number }[] } }) {
  return (
    <Panel title="Cost, at API prices">
      <div className="text-[28px] font-bold tracking-tight">{money(cost.total)}</div>
      {cost.total > 0 && (
        <div className="flex h-2.5 overflow-hidden rounded-md" aria-hidden="true">
          {cost.roles.map((r, i) => (
            <span key={r.role} style={{ width: `${(r.cost / cost.total) * 100}%`, background: swatches[i % swatches.length] }} />
          ))}
        </div>
      )}
      <ul className="m-0 flex list-none flex-col gap-1.5 p-0 text-[13px]">
        {cost.roles.map((r, i) => (
          <li key={r.role} className="flex justify-between gap-2">
            <span className="flex min-w-0 items-center gap-2 wrap-anywhere">
              <span aria-hidden="true" className="size-2.5 rounded-[3px]" style={{ background: swatches[i % swatches.length] }} />
              {roleLabel(r.role)}
            </span>
            <span>{money(r.cost)}</span>
          </li>
        ))}
      </ul>
    </Panel>
  );
}

export function Glance({ facts }: { facts: Fact[] }) {
  return (
    <Panel title="At a glance">
      <dl className="m-0 grid grid-cols-2 gap-3">
        {facts.map((f) => (
          <div key={f.label} className="flex min-w-0 flex-col gap-0.5">
            <dt className="text-xs text-muted">{f.label}</dt>
            <dd className="m-0 font-semibold wrap-anywhere">{f.value}</dd>
          </div>
        ))}
      </dl>
    </Panel>
  );
}

export function AfterMerge({ steps }: { steps: string[] }) {
  return (
    <Panel title="After merge, by a person" className="border-[#FED7AA] bg-[#FFF7ED] text-[#431407] [&_h2]:text-[#7C2D12]">
      <ul className="m-0 flex list-disc flex-col gap-1.5 pl-5 text-[13px] leading-normal wrap-anywhere">
        {steps.map((s, i) => (
          <li key={i}>{s}</li>
        ))}
      </ul>
    </Panel>
  );
}
