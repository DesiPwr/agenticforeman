import type { ProjectChange } from "@/api/types";
import { labelOf } from "./fields";

const at = (iso: string) => new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(new Date(iso));
const shown = (v: string) => (v === "" ? "(none)" : v);

// History is a project's kept changes, newest first: who changed which
// field from what to what, and when.
export function History({ changes }: { changes?: ProjectChange[] }) {
  if (!changes) return <p className="m-0 text-muted">Loading the history…</p>;
  if (changes.length === 0) return <p className="m-0 text-muted">No changes yet.</p>;
  return (
    <ol className="m-0 flex list-none flex-col divide-y divide-line p-0">
      {[...changes].reverse().map((c) => (
        <li key={c.id} className="flex flex-col gap-1 py-2.5">
          {c.changes.map((s) => (
            <p key={s.field} className="m-0 break-words">
              {c.by} changed {labelOf(s.field)} from {shown(s.from)} to {shown(s.to)}
            </p>
          ))}
          {c.at && (
            <time dateTime={c.at} className="font-mono text-[13px] text-muted">
              {at(c.at)}
            </time>
          )}
        </li>
      ))}
    </ol>
  );
}
