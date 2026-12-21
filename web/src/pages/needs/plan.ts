import type { PlanView } from "@/api/types";

// Parallelism is how much of a plan builds at once, as GET /runs/{run}/plan
// sends it: its tickets, its longest chain of holds and
// blockers, and the expected peak of builders under the cap builders. The
// shared PlanView type does not name it yet, so it is read here.
export interface Parallelism {
  tickets: number;
  chain: string[];
  peak: number;
  builders?: number;
}

export type PlanWithParallelism = PlanView & { parallelism?: Parallelism };

export const parallelismOf = (v: PlanView): Parallelism | undefined => (v as PlanWithParallelism).parallelism;
