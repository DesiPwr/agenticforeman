import { useState, type FormEvent } from "react";
import type { Project, ProjectEdit } from "@/api/types";
import { Button } from "@/components/ui/button";
import { alertClass, Field, fieldClass, labelOf, refusalOf, savedClass, type Refusal } from "./fields";
import { OtherRepos, othersOf, otherValuesOf, type OtherRepoValues } from "./OtherRepos";

// ProjectValues are a project's own fields as the form holds them: checks
// are one command a line, and others its repos besides its own.
export interface ProjectValues {
  name: string;
  repo: string;
  github_repo: string;
  pack: string;
  base: string;
  checks: string;
  others: OtherRepoValues[];
}

type TextField = Exclude<keyof ProjectValues, "others">;

const text = (v: unknown) => (typeof v === "string" ? v : "");

export function valuesOf(p: Project): ProjectValues {
  const checks = Array.isArray(p.options.Checks) ? (p.options.Checks as string[]) : [];
  return {
    name: p.name,
    repo: text(p.options.Repo),
    github_repo: text(p.options.GitHubRepo),
    pack: p.pack ?? "",
    base: text(p.options.Base),
    checks: checks.join("\n"),
    others: otherValuesOf(p.options),
  };
}

export const checksOf = (v: string) =>
  v
    .split("\n")
    .map((c) => c.trim())
    .filter(Boolean);

// changesOf names only the fields that differ from was, so a save sends
// what the person changed and no more.
export function changesOf(was: ProjectValues, now: ProjectValues): ProjectEdit {
  const edit: ProjectEdit = {};
  for (const k of ["repo", "github_repo", "pack", "base"] as const) {
    if (now[k].trim() !== was[k]) edit[k] = now[k].trim();
  }
  if (checksOf(now.checks).join("\n") !== checksOf(was.checks).join("\n")) edit.checks = checksOf(now.checks);
  if (JSON.stringify(othersOf(now.others)) !== JSON.stringify(othersOf(was.others))) edit.other_repos = othersOf(now.others);
  return edit;
}

const hints: Partial<Record<TextField, string>> = {
  repo: "The local clone afm builds from",
  github_repo: "owner/name",
  pack: "Empty for the server's pack",
  checks: "One command a line, run in order before a pull request opens",
};

interface Props {
  initial: ProjectValues;
  // withName is a new project's form, which asks for its name too.
  withName?: boolean;
  label: string;
  submit: string;
  // save keeps the values, or throws the server's refusal. It returns what
  // to say once they are kept, or undefined when the form goes away.
  save: (v: ProjectValues) => Promise<string | undefined>;
  // onRefused takes a refusal of a field this form does not hold, such as
  // who is changing it, and says whether it showed it.
  onRefused?: (r: Refusal) => boolean;
  onCancel?: () => void;
}

// ProjectForm creates a project or edits one in place: its repository,
// GitHub repository, pack, base branch, checks and other repos. The server checks
// every value; a refusal is shown next to the field it names.
export function ProjectForm({ initial, withName, label, submit, save, onRefused, onCancel }: Props) {
  const [v, setV] = useState(initial);
  const [refusal, setRefusal] = useState<Refusal>();
  const [saved, setSaved] = useState<string>();
  const [busy, setBusy] = useState(false);
  const fields = (withName ? ["name"] : []).concat(["repo", "github_repo", "pack", "base"]) as TextField[];
  const owned = [...fields, "checks", "other_repos"] as string[];
  const errorOf = (k: string) => (refusal?.field === k ? refusal.text : undefined);
  const set = (k: TextField) => (value: string) => setV((o) => ({ ...o, [k]: value }));

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setRefusal(undefined);
    setSaved(undefined);
    try {
      const said = await save(v);
      if (said) setSaved(said);
    } catch (err) {
      const r = refusalOf(err);
      if (r.field && !owned.includes(r.field) && onRefused?.(r)) return;
      setRefusal(r);
    } finally {
      setBusy(false);
    }
  }

  const other = refusal && (!refusal.field || !owned.includes(refusal.field));
  const idOf = (k: string) => `${withName ? "new" : "edit"}-project-${k}`;
  return (
    <form aria-label={label} noValidate onSubmit={onSubmit} className="flex flex-col gap-4">
      <div className="grid gap-4 sm:grid-cols-2">
        {fields.map((k) => (
          <Field key={k} id={idOf(k)} label={labelOf(k)} hint={hints[k]} error={errorOf(k)}>
            {(p) => <input {...p} className={fieldClass} value={v[k]} onChange={(e) => set(k)(e.target.value)} />}
          </Field>
        ))}
      </div>
      <Field id={idOf("checks")} label={labelOf("checks")} hint={hints.checks} error={errorOf("checks")}>
        {(p) => (
          <textarea
            {...p}
            rows={3}
            className={`${fieldClass} py-2 font-mono`}
            value={v.checks}
            onChange={(e) => set("checks")(e.target.value)}
          />
        )}
      </Field>
      <OtherRepos idPrefix={idOf("repos")} values={v.others} error={errorOf("other_repos")} onChange={(others) => setV((o) => ({ ...o, others }))} />
      {other && (
        <p role="alert" className={alertClass}>
          {refusal.field ? `${labelOf(refusal.field)} ${refusal.text}` : refusal.text}
        </p>
      )}
      {saved && (
        <p role="status" className={savedClass}>
          {saved}
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" disabled={busy}>
          {submit}
        </Button>
        {onCancel && (
          <Button variant="ghost" className="border border-line" onClick={onCancel}>
            Cancel
          </Button>
        )}
      </div>
    </form>
  );
}
