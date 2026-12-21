import type { ActivityLine } from "./types";

// Work is the Work screen across servers (docs/contracts/work.md): each
// server's gauges, the runs, every ticket's stage, wait and time per step,
// the agents running now, one activity feed newest first, and the epics.
// It lives in its own file, apart from types.ts, which belongs to the
// operator feed's contract.
export interface Work {
  servers: WorkServer[];
  runs: WorkRun[];
  tickets: WorkTicket[];
  agents: WorkAgent[];
  activity: WorkEvent[];
  epics: WorkEpic[];
}

// WorkServer is a server and its gauges; error says why it was not read.
export interface WorkServer {
  name: string;
  error?: string;
  gauges: WorkGauges;
}

export interface WorkGauges {
  building: number;
  builders: number;
  held_apart: number;
  holds: { run: number; ticket: string; why: string }[];
  usage?: number;
  usage_max?: number;
  memory_free_bytes: number;
  memory_total_bytes: number;
  builder_memory_bytes?: number;
  disk_free_bytes: number;
}

export interface WorkRun {
  server: string;
  id: number;
  epic: string;
  state: string;
  started_at: string;
  tickets: number;
  merged: number;
  building: number;
}

// What a ticket waits on: "" while afm works on it or it is done.
export type WorkWait = "builder" | "plan" | "ticket" | "you" | "ci" | "approval" | "merge" | (string & {});

export interface WorkTicket {
  server: string;
  run: number;
  epic: string;
  key: string;
  repo?: string;
  stage: string;
  waits?: WorkWait;
  why?: string;
  pr?: number;
  started_at?: string;
  total_seconds: number;
  steps: { step: string; seconds: number }[];
  slowest?: string;
  // machine is where the ticket was last placed to build, and placed_why
  // the reason in plain words.
  machine?: string;
  placed_why?: string;
  // first says an operator put the ticket first in its run, so it takes
  // the next free builder ahead of the rest.
  first?: boolean;
  // pin is the machine a person pinned the ticket to, which builds every
  // turn of it.
  pin?: string;
}

export interface WorkAgent {
  server: string;
  run: number;
  ticket?: string;
  agent: string;
  role: string;
  doing: string;
  since?: string;
}

export interface WorkEvent {
  server: string;
  run: number;
  ticket?: string;
  agent: string;
  text: string;
  at: string;
}

export interface WorkEpic {
  server: string;
  epic: string;
  name?: string;
  stage: string;
  done: number;
  total: number;
  now: ActivityLine;
  next: ActivityLine;
  runs: number[];
}
