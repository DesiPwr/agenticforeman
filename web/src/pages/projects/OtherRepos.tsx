import type { RepoOptions } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Field, fieldClass, labelOf } from "./fields";

// OtherRepoValues are one of a project's repos besides its own, as the form
// holds them: checks are one command a line. kept is the repo as it was
// read, so a save keeps the fields the form does not edit (remote,
// worktrees), since a change replaces the whole list.
export interface OtherRepoValues {
  github_repo: string;
  repo: string;
  base: string;
  checks: string;
  kept?: RepoOptions;
}

const text = (v: unknown) => (typeof v === "string" ? v : "");
const lines = (v: string) =>
  v
    .split("\n")
    .map((c) => c.trim())
    .filter(Boolean);

// otherValuesOf reads a project's other repos from its options.
export function otherValuesOf(options: Record<string, unknown>): OtherRepoValues[] {
  const others = Array.isArray(options.OtherRepos) ? (options.OtherRepos as RepoOptions[]) : [];
  return others.map((r) => ({
    github_repo: text(r.GitHubRepo),
    repo: text(r.Repo),
    base: text(r.Base),
    checks: (Array.isArray(r.Checks) ? r.Checks : []).join("\n"),
    kept: r,
  }));
}

// othersOf is the other repos as the server keeps them: each as it was
// read, with the form's fields over it, leaving out a base or checks not
// given, so the repo takes its defaults.
export function othersOf(values: OtherRepoValues[]): RepoOptions[] {
  return values.map((v) => {
    const r: RepoOptions = { ...v.kept, GitHubRepo: v.github_repo.trim(), Repo: v.repo.trim() };
    delete r.Base;
    delete r.Checks;
    if (v.base.trim()) r.Base = v.base.trim();
    if (lines(v.checks).length > 0) r.Checks = lines(v.checks);
    return r;
  });
}

const blank: OtherRepoValues = { github_repo: "", repo: "", base: "", checks: "" };

interface Props {
  idPrefix: string;
  values: OtherRepoValues[];
  error?: string;
  onChange: (v: OtherRepoValues[]) => void;
}

// OtherRepos are the repos a project holds besides its own, each with its
// GitHub repository, local path, base branch and checks, so one run of the
// project builds tickets across them. Repo 1 is the project's own.
export function OtherRepos({ idPrefix, values, error, onChange }: Props) {
  const set = (i: number, k: keyof OtherRepoValues, v: string) => onChange(values.map((r, j) => (j === i ? { ...r, [k]: v } : r)));
  return (
    <fieldset className="m-0 flex flex-col gap-3 border-0 p-0">
      <legend className="mb-1 text-[13px] font-medium">{labelOf("other_repos")}</legend>
      {values.map((r, i) => {
        const n = i + 2;
        const id = (k: string) => `${idPrefix}-other-${n}-${k}`;
        return (
          <div key={n} className="grid gap-3 rounded-lg border border-line p-3 sm:grid-cols-2">
            {(["github_repo", "repo", "base"] as const).map((k) => (
              <Field key={k} id={id(k)} label={`${labelOf(k)} of repo ${n}`} hint={k === "base" ? "Empty for the repo's default branch" : undefined}>
                {(p) => <input {...p} className={fieldClass} value={r[k]} onChange={(e) => set(i, k, e.target.value)} />}
              </Field>
            ))}
            <Field id={id("checks")} label={`${labelOf("checks")} of repo ${n}`} hint="One command a line; empty runs the project's checks">
              {(p) => <textarea {...p} rows={2} className={`${fieldClass} py-2 font-mono`} value={r.checks} onChange={(e) => set(i, "checks", e.target.value)} />}
            </Field>
            <div>
              <Button type="button" variant="ghost" className="border border-line" onClick={() => onChange(values.filter((_, j) => j !== i))}>
                Remove repo {n}
              </Button>
            </div>
          </div>
        );
      })}
      {error && <p className="m-0 rounded-md bg-[#FFEDD5] px-2 py-1 text-[13px] text-[#9A3412]">{error}</p>}
      <div>
        <Button type="button" variant="ghost" className="border border-line" onClick={() => onChange([...values, blank])}>
          Add a repo
        </Button>
      </div>
    </fieldset>
  );
}
