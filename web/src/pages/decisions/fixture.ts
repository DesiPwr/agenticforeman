import type { PersonDecision } from "@/api/types";

// run44 is a decision to put to a person: DEV-138 asked
// to add who did each step to DEV-137's frozen timeline contract, and the
// architect held DEV-138 for a person to choose.
export const run44: PersonDecision = {
  id: 1,
  run_id: 44,
  asker: "architect",
  question: "Add who did each step to DEV-137's frozen timeline contract?",
  tickets: ["DEV-137", "DEV-138"],
  hold: ["DEV-138"],
  options: ["Add actor fields as contract v3", "Keep v2; DEV-138 drops who did each step"],
  recommended: 1,
  reason: "DEV-138's criteria need who did each step",
  state: "open",
  filed: "2026-11-30T09:00:00Z",
  applied: [],
};

// answered is run44 once a person chose an option, before afm applied it.
export function answered(by: string, option: number, note = ""): PersonDecision {
  return { ...run44, state: "answered", answer: option, note, answered_by: by, answered_at: "2026-11-30T10:00:00Z" };
}

// applied is run44 answered with option 1 and applied: the contract's next
// version, DEV-138's criteria, and DEV-138 resumed.
export const applied: PersonDecision = {
  ...answered("naresh", 1),
  applied_at: "2026-11-30T10:05:00Z",
  applied: [
    { at: "2026-11-30T10:03:00Z", run_id: 45, ticket: "DEV-137", step: "contract", detail: "api.backend goes to v3 with actor fields." },
    { at: "2026-11-30T10:04:00Z", run_id: 45, ticket: "DEV-138", step: "criteria", detail: "Its criteria now name contract v3." },
    { at: "2026-11-30T10:05:00Z", run_id: 45, ticket: "DEV-138", step: "resumed", detail: "Resumed with the decision." },
  ],
};
