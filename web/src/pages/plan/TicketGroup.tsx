import type { ReactNode } from "react";
import type { PickTicket } from "./picker";

// TicketGroup is one group of tickets to tick for a run, named by its repo
// or tracker project, with how many are picked. children say which
// project the group's run starts from.
export function TicketGroup({
  name,
  tickets,
  picked,
  onToggle,
  children,
}: {
  name: string;
  tickets: PickTicket[];
  picked: Set<string>;
  onToggle: (key: string) => void;
  children?: ReactNode;
}) {
  const count = tickets.filter((t) => picked.has(t.key)).length;
  return (
    <fieldset className="m-0 flex min-w-0 flex-col gap-2 rounded-lg border border-line p-3">
      <legend className="px-1 text-[13px] font-semibold">{name}</legend>
      <p className="m-0 text-[13px] text-muted">
        {count} of {tickets.length} tickets picked
      </p>
      {children}
      {tickets.map((t) => (
        <label key={t.key} className="flex min-h-8 items-center gap-2.5">
          <input type="checkbox" className="size-4" checked={picked.has(t.key)} onChange={() => onToggle(t.key)} />
          {t.title ? `${t.key} ${t.title}` : t.key}
        </label>
      ))}
    </fieldset>
  );
}

// toggled is picked with key added, or taken out when it was there.
export function toggled(picked: Set<string>, key: string): Set<string> {
  const next = new Set(picked);
  if (!next.delete(key)) next.add(key);
  return next;
}
