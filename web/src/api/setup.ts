import type { EpicRow, FeedItem } from "./types";

// The Setup screen's types, as GET /switches, GET /connections,
// POST /repos/inspect and GET /capacity answer them.

// Switch is one switch for what afm does without asking.
export interface Switch {
  name: string;
  label: string;
  means: string;
  on: boolean;
  default: boolean;
  by?: string;
  at?: string;
}

// Connection is one thing afm's work reaches, live: the tracker, the code
// host, an MCP server the pack names, or the operator's Claude session.
export interface Connection {
  name: string;
  kind: "tracker" | "code_host" | "mcp" | "claude" | (string & {});
  label: string;
  state: "up" | "down";
  detail?: string;
  fix?: string;
  checked_at: string;
}

// RepoInspection is what afm read from a repository address for a new
// project, for the operator to confirm.
export interface RepoInspection {
  address: string;
  name: string;
  github_repo: string;
  clone: string;
  base: string;
  checks: string[];
  test_command?: string;
  compose: string[];
  recipe?: string;
  notes: string[];
}

// Capacity is the machine, each project's builder limits and every server.
export interface Capacity {
  machine: {
    cpus: number;
    free_memory_mb: number;
    load: number;
    load_cap: number;
    memory_floor_mb: number;
    cpu_idle: number; // -1 when it cannot be read
    cpu_idle_floor: number; // 0 for none
    cpu_idle_floor_default: boolean;
    room: boolean;
    why?: string;
  };
  projects: {
    name: string;
    builders: number;
    qa: number;
    reviewers: number;
    max_agents: number;
    cpu_idle_floor: number;
    cpu_idle_floor_default: boolean;
  }[];
  servers: { name: string; this?: boolean; state: "up" | "down"; version?: string; detail?: string }[];
}

// EpicPin is an epic's row with the prototype commit its latest version
// pins, which GET /epics sends.
export type EpicPin = EpicRow & { prototype?: string };

export type SetupSection = "switches" | "repos" | "connections" | "capacity" | "checks";

// SetupFix is the part of Setup that fixes a feed item, and the address
// Add a repo is filled with.
export interface SetupFix {
  label: string;
  section: SetupSection;
  repo?: string;
}

// unplacedRepo is the repo an unplaced item needs, as its details say it:
// "<ticket> needs <repo>, which no kept project holds: ...".
function unplacedRepo(it: FeedItem): string | undefined {
  const m = /^\S+ needs (\S+?), which/.exec(it.details);
  return m?.[1];
}

// setupFix works out, from an item's kind and fields, the part of Setup
// that fixes it; undefined for an item no setting blocks.
export function setupFix(it: FeedItem): SetupFix | undefined {
  switch (it.kind) {
    case "setup":
      return { label: "Open Setup checks", section: "checks" };
    case "connection":
      // A named server that does not answer is connection:<its name>;
      // every other is one of this server's connections.
      return it.id === `connection:${it.server}`
        ? { label: "Open Servers", section: "capacity" }
        : { label: "Open Connections", section: "connections" };
    case "unplaced":
      return { label: "Add the repo", section: "repos", repo: unplacedRepo(it) };
  }
  return undefined;
}

// The worker machines' types, as GET /workers and GET
// /workers/link answer them.

// JoinLink is the conductor's join link. link is the text to copy, empty
// unless state is on; hours is how long a new link lasts (a setting).
export interface JoinLink {
  state: "none" | "on" | "off" | "used" | "expired";
  link: string;
  fingerprint: string;
  addresses: string[];
  made_by?: string;
  made_at?: string;
  expires_at?: string;
  used_by?: string;
  used_at?: string;
  off_by?: string;
  off_at?: string;
  hours: number;
}

// WorkerCheck is one check a machine ran on itself before asking to join.
export interface WorkerCheck {
  name: string;
  ok: boolean;
  detail: string;
}

// Recommendation is what afm proposes to approve of a machine, why, and
// what it left out and why.
export interface Recommendation {
  servers: string[];
  slots: number;
  repos: string[];
  reasons: { what: string; why: string }[];
  left_out: { kind: string; name: string; why: string }[];
}

// WorkerMachine is a machine that joined or asked to: what it offered,
// what it is allowed, afm's recommendation and its history. servers ["*"]
// serves every server, [] none.
export interface WorkerMachine {
  name: string;
  owner: string;
  fingerprint: string;
  state: string;
  servers: string[];
  servers_offered: string[];
  // server_choices are the servers it may be set to serve: those it
  // offered, or every one of the conductor's when it offered all.
  server_choices: string[];
  slots_offered: number;
  slots_allowed: number;
  repos_offered: string[];
  repos_allowed: string[];
  hours_offered: string;
  hours_allowed: string;
  afm_version: string;
  created_at: string;
  checks: WorkerCheck[] | null;
  recommendation?: Recommendation;
  history: { by: string; what: string; detail: string; at: string }[];
}

// WorkerAllowance approves or changes a machine; a part left out is as
// recommended, or as it was.
export interface WorkerAllowance {
  servers?: string[];
  slots?: number;
  repos?: string[];
  hours?: string;
}
