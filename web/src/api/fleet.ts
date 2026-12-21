// Setup's remote resources screens, as GET /workers/board,
// GET /workers/{name}/panel and the timings routes answer.
import type { WorkerMachine } from "./setup";

// WorkerTicket is a ticket a machine holds now.
export interface WorkerTicket {
  ticket: string;
  run: number;
  since: string;
}

// WorkerRow is one machine as Setup lists it: online is the live dot,
// work says why it is or is not getting work.
export interface WorkerRow extends WorkerMachine {
  last_seen?: string;
  online: boolean;
  slots_busy: number;
  building: WorkerTicket[];
  takes_work: boolean;
  work: string;
}

// WorkerImpact is what removing a machine affects.
export interface WorkerImpact {
  name: string;
  tickets: WorkerTicket[];
  says: string;
}

export interface WorkerFigure {
  at: string;
  slots_busy: number;
  load: number;
  memory_free_mb: number;
  disk_free_mb: number;
  usage: number;
  round_trip_ms: number;
}

export interface StepTime {
  step: string;
  started_at: string;
  ended_at?: string;
  seconds: number;
  outcome: string;
}

export interface TicketTiming {
  run: number;
  ticket: string;
  repo: string;
  machine: string;
  steps: StepTime[];
  seconds: number;
  done: boolean;
}

export interface RepoSpeed {
  repo: string;
  tickets: number;
  minutes: number;
  conductor_tickets: number;
  conductor_minutes: number;
  says: string;
}

export interface WorkerTimings {
  machine: string;
  tickets: TicketTiming[];
  speed: RepoSpeed[];
}

export interface WorkerPanel {
  row: WorkerRow;
  figures: WorkerFigure[];
  timings: WorkerTimings;
}
