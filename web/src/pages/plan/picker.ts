import type { Draft, Project } from "@/api/types";

// PickTicket is a ticket a person may tick for a run.
export interface PickTicket {
  key: string;
  title?: string;
}

// RepoGroup is the created tickets drafted for one repo.
export interface RepoGroup {
  repo: string;
  tickets: PickTicket[];
}

const norm = (s: unknown) => (typeof s === "string" ? s.trim().toLowerCase().replace(/\/+$/, "") : "");
const last = (s: string) => s.slice(s.lastIndexOf("/") + 1);

// otherRepos are a project's repos besides its own, as its options keep them.
function otherRepos(p: Project): { GitHubRepo?: unknown; Repo?: unknown }[] {
  const o = p.options.OtherRepos;
  return Array.isArray(o) ? (o as { GitHubRepo?: unknown; Repo?: unknown }[]) : [];
}

// matchesRepo reports whether a draft's repo names a kept project: its
// name, or the GitHub repo or folder of any of its repos, in full or by
// the last part. The server's repoMatches (internal/app/ticketrepo.go)
// keeps the same rule and refuses a run that breaks it.
export function matchesRepo(p: Project, repo: string): boolean {
  const r = norm(repo);
  if (r === "") return false;
  const names = [p.name, p.options.GitHubRepo, p.options.Repo, ...otherRepos(p).flatMap((o) => [o.GitHubRepo, o.Repo])];
  return names.map(norm).some((n) => n !== "" && (n === r || last(n) === r));
}

// coversRepos reports whether a kept project holds every one of repos and
// more than one repo, so one run of it can plan them all.
export function coversRepos(p: Project, repos: string[]): boolean {
  return otherRepos(p).length > 0 && repos.length > 0 && repos.every((r) => matchesRepo(p, r));
}

// RepoChoice is one repo of an epic and the kept projects that hold it,
// those holding every repo of the epic first.
export interface RepoChoice {
  repo: string;
  projects: string[];
}

// repoChoices are the kept projects each of repos may take its options
// from; a repo none holds has none.
export function repoChoices(projects: Project[], repos: string[]): RepoChoice[] {
  const all = (p: Project) => repos.every((r) => matchesRepo(p, r));
  const ordered = [...projects.filter(all), ...projects.filter((p) => !all(p))];
  return repos.map((repo) => ({ repo, projects: ordered.filter((p) => matchesRepo(p, repo)).map((p) => p.name) }));
}

// groupByRepo groups the tickets created from drafts by the repo each was
// drafted for, in the order drafted.
export function groupByRepo(drafts: Draft[]): RepoGroup[] {
  const groups: RepoGroup[] = [];
  for (const d of drafts) {
    if (d.state !== "created" || !d.ticket) continue;
    let g = groups.find((x) => x.repo === d.repo);
    if (!g) {
      g = { repo: d.repo, tickets: [] };
      groups.push(g);
    }
    g.tickets.push({ key: d.ticket, title: d.summary });
  }
  return groups;
}
