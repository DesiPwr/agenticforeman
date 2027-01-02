// Worker machines' resources, as GET /workers/resources and GET
// /workers/{name}/resources answer them.

// Share is one of afm's agents or stacks on a machine and what it uses.
export interface Share {
  name: string;
  cpu_percent: number;
  memory_mb: number;
}

// Resources is one report of a worker's figures.
export interface Resources {
  machine: string;
  at: string;
  os?: string; // missing from an older worker's report
  cpus: number;
  load: number;
  cpu_idle: number;
  memory_total_mb: number;
  memory_free_mb: number;
  disk_free_mb: number;
  docker_disk_free_mb: number;
  docker_limit_mb: number;
  docker_used_mb: number;
  agents: Share[];
  stacks: Share[];
  checks?: { lease: string; memory_mb: number }[]; // missing when none runs, and from an older worker
  power: "mains" | "battery" | "unknown" | (string & {});
  battery_percent: number;
  woke_at: string;
  owner_cpu_percent: number;
  usage: number;
  weekly_usage: number;
  slots_busy: number;
  round_trip_ms: number;
  affordable: number;
}

// Alert is one of a machine's figures under its limit.
export interface MachineAlert {
  figure: string;
  value: number;
  limit: number;
  text: string;
}

// WorkerResources is a worker's row: approved beside what it affords now,
// the lower of the two it is handed, why the usual checks hold it, and its
// latest figures.
export interface WorkerResources {
  name: string;
  state: string;
  servers: string[];
  approved: number;
  affordable: number;
  slots: number;
  held: string;
  alerts: MachineAlert[];
  latest: Resources | null;
}

// MachineFigures are one reading of a machine's figure history.
export interface MachineFigures {
  at: string;
  slots_busy: number;
  load: number;
  memory_free_mb: number;
  disk_free_mb: number;
  usage: number;
  round_trip_ms: number;
}

// WorkerHistory is a machine's panel: its figure history and the reports
// beside it.
export interface WorkerHistory {
  name: string;
  approved: number;
  figures: MachineFigures[];
  extras: Resources[];
}

// Worker machines' links, as GET /workers/links answers.

export interface Versions {
  afm: string;
  pack: string;
}

// WorkerLink is one machine's link: its addresses, the route it uses, over
// which network and why, the versions it runs, and whether it may take
// work, saying what its owner must update when not.
export interface WorkerLink {
  machine: string;
  state: string;
  addresses: string[];
  route: string;
  kind: string;
  why: string;
  last_seen: string;
  afm_version: string;
  pack_version: string;
  conductor: Versions;
  work: boolean;
  needs?: string;
}

// MovedWork is a ticket taken back from a machine, and the machine it
// builds on now ("" while it waits to be placed again).
export interface MovedWork {
  ticket: string;
  run: number;
  to: string;
}

// MachinePresence is a machine as GET /workers/presence shows it:
// its state, when it last checked in, since when it is in that state and
// why, and the work taken back from it while offline or paused.
export interface MachinePresence {
  machine: string;
  state: string;
  last_seen: string;
  since: string;
  why: string;
  work: MovedWork[];
}

// WorkerLinkList is the conductor's side: whether it listens for workers,
// where and with which key, what its firewall check found, its versions,
// and each machine's link.
export interface WorkerLinkList {
  listening: boolean;
  addresses: string[];
  fingerprint: string;
  firewall: string;
  conductor: Versions;
  machines: WorkerLink[];
}
