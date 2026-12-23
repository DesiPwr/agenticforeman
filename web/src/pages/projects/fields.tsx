import type { ReactNode } from "react";
import { ApiError } from "@/api/client";
import { Card } from "@/components/ui/card";

// labels names each field of a project and its settings as the page shows
// them, by the name the API gives it, so a refusal or a history entry
// reads the same as the form.
export const labels: Record<string, string> = {
  name: "Name",
  repo: "Repository path",
  github_repo: "GitHub repository",
  pack: "Pack",
  base: "Base branch",
  checks: "Checks",
  other_repos: "Other repos",
  builders: "Builders",
  qa: "QA agents",
  reviewers: "Reviewers",
  max_agents: "Agent cap",
  max_sandbox: "Sandbox cap",
  turn_timeout: "Turn timeout",
  check_timeout: "Check timeout",
  review_rounds: "Review rounds",
  poll: "Poll interval",
  usage_max: "Plan usage limit",
  weekly_cap: "Weekly usage cap",
  cpu_idle_floor: "CPU idle floor",
  cpu_idle_floor_off: "CPU idle floor off",
};

export const labelOf = (field: string) => labels[field] ?? field;

export const fieldClass =
  "min-h-10 w-full rounded-lg border border-line bg-card px-3 text-sm text-ink placeholder:text-muted aria-invalid:border-[#9A3412] aria-invalid:border-2";

export const alertClass = "m-0 rounded-lg border border-[#FED7AA] bg-[#FFEDD5] p-3 text-[#9A3412]";
export const savedClass = "m-0 rounded-lg border border-[#BBF7D0] bg-[#DCFCE7] p-3 text-[#166534]";

// Refusal is why the server refused a change: the field it names, if any,
// and the reason to show next to it, or its whole message when it names
// none.
export interface Refusal {
  field?: string;
  text: string;
}

export function refusalOf(err: unknown): Refusal {
  if (err instanceof ApiError && err.field) return { field: err.field, text: err.reason ?? err.message };
  return { text: err instanceof Error ? err.message : String(err) };
}

// The props that tie an input to its label and to the refusal shown under
// it.
export interface InputProps {
  id: string;
  "aria-invalid"?: true;
  "aria-describedby"?: string;
}

// Field is a labelled input with its hint, or the server's refusal of it
// in the hint's place. The refusal's colours pass 4.5:1 in both themes.
export function Field({
  id,
  label,
  hint,
  error,
  children,
}: {
  id: string;
  label: string;
  hint?: string;
  error?: string;
  children: (p: InputProps) => ReactNode;
}) {
  const said = error ? `${id}-error` : hint ? `${id}-hint` : undefined;
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <label htmlFor={id} className="text-[13px] font-medium">
        {label}
      </label>
      {children({ id, "aria-invalid": error ? true : undefined, "aria-describedby": said })}
      {error ? (
        <p id={`${id}-error`} className="m-0 rounded-md bg-[#FFEDD5] px-2 py-1 text-[13px] text-[#9A3412]">
          {error}
        </p>
      ) : (
        hint && (
          <p id={`${id}-hint`} className="m-0 text-[13px] text-muted">
            {hint}
          </p>
        )
      )}
    </div>
  );
}

// Section is a card headed by its title, which names it as a region.
export function Section({ id, title, children }: { id: string; title: string; children: ReactNode }) {
  return (
    <section aria-labelledby={id}>
      <Card className="flex flex-col gap-4">
        <h2 id={id} className="m-0 text-[15px] font-semibold">
          {title}
        </h2>
        {children}
      </Card>
    </section>
  );
}
