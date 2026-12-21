import { useCallback, useEffect, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { RepoInspection } from "@/api/setup";
import type { Project } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Section } from "@/components/ui/section";
import { projectHref } from "@/routes";
import { alertClass, message } from "./common";

const field = "min-h-10 w-full rounded-lg border border-line bg-card px-3 text-sm";
const list = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : []);
const text = (v: unknown) => (typeof v === "string" ? v : "");

// named is a project's named one-test commands, sorted by name.
const named = (v: unknown): [string, string][] =>
  v && typeof v === "object"
    ? Object.entries(v as Record<string, unknown>)
        .filter((e): e is [string, string] => typeof e[1] === "string")
        .sort(([a], [b]) => a.localeCompare(b))
    : [];

// TestCommands shows a project's one-test commands: the unnamed one
// run_check uses by default, then each named one a builder picks by name,
// set with afm project set <name> test_command.<runner>=<command>.
function TestCommands({ options }: { options: Record<string, unknown> }) {
  const unnamed = text(options.TestCommand);
  const each = named(options.TestCommands);
  if (!unnamed && each.length === 0) return null;
  return (
    <span className="text-[13px] text-muted">
      {unnamed && (
        <>
          one-test: <code className="font-mono">{unnamed}</code>
        </>
      )}
      {each.map(([name, cmd]) => (
        <span key={name} className="ml-3">
          {name}: <code className="font-mono">{cmd}</code>
        </span>
      ))}
    </span>
  );
}

// Repos is every kept project with its base and checks, linking to its
// page (its fields, other repos, settings, history and Try), and Add a
// repo, which reads a repository address for the operator to confirm.
// address fills Add a repo, as a Needs you item asks.
export function Repos({ client, address }: { client: ApiClient; address?: string }) {
  const [projects, setProjects] = useState<Project[]>();
  const [error, setError] = useState<string>();
  const [adding, setAdding] = useState(address !== undefined);
  const [added, setAdded] = useState<string>();
  const load = useCallback(() => {
    client.projects().then(setProjects, (err: unknown) => setError(message(err)));
  }, [client]);
  useEffect(load, [load]);

  return (
    <Section id="setup-repos" title="Repos">
      <div className="flex flex-col gap-3 px-4.5 py-3.5">
        {error && (
          <p role="alert" className={alertClass}>
            The projects could not be read: {error}
          </p>
        )}
        {projects?.length === 0 && <p className="m-0 text-muted">No repos yet. Add one to build its tickets.</p>}
        <ul aria-label="Projects" className="m-0 flex list-none flex-col divide-y divide-line p-0">
          {projects?.map((p) => (
            <li key={p.name} className="flex flex-wrap items-baseline gap-x-4 gap-y-1 py-2">
              <a href={projectHref(p.name)} className="font-semibold text-link">
                {p.name}
              </a>
              <span className="font-mono text-[13px] text-muted">{text(p.options.GitHubRepo)}</span>
              <span className="text-[13px]">base {text(p.options.Base) || "the repo's default"}</span>
              <span className="text-[13px] text-muted">checks: {list(p.options.Checks).join(", ") || "from the pack or Makefile"}</span>
              <TestCommands options={p.options} />
            </li>
          ))}
        </ul>
        <p className="m-0 text-sm text-muted">Open a repo for its fields, other repos, checks, settings, history and Try the stack.</p>
        {added && (
          <p role="status" className="m-0 rounded-[14px] border border-[#BBF7D0] bg-[#DCFCE7] p-4 text-[#166534]">
            Added {added}. <a href={projectHref(added)}>Open it</a>
          </p>
        )}
        {adding ? (
          <AddRepo
            client={client}
            initial={address ?? ""}
            onCancel={() => setAdding(false)}
            onAdded={(name) => {
              setAdding(false);
              setAdded(name);
              load();
            }}
          />
        ) : (
          <div>
            <Button onClick={() => setAdding(true)}>Add a repo</Button>
          </div>
        )}
      </div>
    </Section>
  );
}

// AddRepo takes a repository address, has afm read its base, checks and
// test setup, and creates the project once the operator confirms them.
function AddRepo({ client, initial, onCancel, onAdded }: { client: ApiClient; initial: string; onCancel: () => void; onAdded: (name: string) => void }) {
  const [address, setAddress] = useState(initial);
  const [read, setRead] = useState<RepoInspection>();
  const [name, setName] = useState("");
  const [base, setBase] = useState("");
  const [checks, setChecks] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  async function inspect() {
    setBusy(true);
    setError(undefined);
    try {
      const got = await client.inspectRepo(address.trim());
      setRead(got);
      setName(got.name);
      setBase(got.base);
      setChecks(got.checks.join("\n"));
    } catch (err) {
      setError(message(err));
    } finally {
      setBusy(false);
    }
  }

  async function confirm(r: RepoInspection) {
    setBusy(true);
    setError(undefined);
    const options = {
      Repo: r.clone,
      GitHubRepo: r.github_repo,
      Base: base.trim(),
      Remote: "origin",
      Checks: checks
        .split("\n")
        .map((c) => c.trim())
        .filter(Boolean),
      ...(r.test_command ? { TestCommand: r.test_command } : {}),
      ...(r.compose.length > 0 && { Compose: r.compose }),
    };
    try {
      const p = await client.createProject({ name: name.trim(), pack: "", options });
      onAdded(p.name);
    } catch (err) {
      setError(message(err));
      setBusy(false);
    }
  }

  return (
    <div className="flex flex-col gap-3 rounded-[14px] border border-line p-4">
      <label className="flex flex-col gap-1 text-sm font-semibold">
        Repository address
        <input
          className={field}
          value={address}
          placeholder="owner/name, a git URL or a path"
          onChange={(e) => setAddress(e.target.value)}
        />
      </label>
      <div className="flex flex-wrap gap-2">
        <Button disabled={busy || address.trim() === ""} onClick={() => void inspect()}>
          Read the repo
        </Button>
        <Button variant="ghost" onClick={onCancel}>
          Cancel
        </Button>
      </div>
      {error && (
        <p role="alert" className={alertClass}>
          {error}
        </p>
      )}
      {read && (
        <div className="flex flex-col gap-3">
          <p className="m-0 text-sm text-muted">
            afm cloned {read.github_repo} into <code className="font-mono">{read.clone}</code>. Check what it read, then confirm.
          </p>
          <label className="flex flex-col gap-1 text-sm font-semibold">
            Project name
            <input className={field} value={name} onChange={(e) => setName(e.target.value)} />
          </label>
          <label className="flex flex-col gap-1 text-sm font-semibold">
            Base branch
            <input className={field} value={base} onChange={(e) => setBase(e.target.value)} />
          </label>
          <label className="flex flex-col gap-1 text-sm font-semibold">
            Checks
            <textarea className={`${field} min-h-20 py-2 font-mono`} value={checks} onChange={(e) => setChecks(e.target.value)} />
          </label>
          <p className="m-0 text-sm">
            Test setup: {read.test_command ? <code className="font-mono">{read.test_command}</code> : "no one-test command"}
            {read.compose.length > 0 ? `, stack from ${read.compose.join(", ")}` : ", no Compose stack"}
            {read.recipe ? `, pack recipe ${read.recipe}` : ""}.
          </p>
          {read.notes.map((n) => (
            <p key={n} className="m-0 text-sm text-[#9A3412]">
              {n}
            </p>
          ))}
          <div>
            <Button disabled={busy || name.trim() === ""} onClick={() => void confirm(read)}>
              Confirm and add
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}
