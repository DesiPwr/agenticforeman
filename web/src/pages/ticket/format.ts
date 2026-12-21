// How the ticket page writes roles, money, numbers and times.

const roles: Record<string, string> = { builder: "Builder", qa: "QA", reviewer: "Reviewer", architect: "Architect", db: "DB agent" };

export const roleLabel = (r: string) => roles[r] ?? r.charAt(0).toUpperCase() + r.slice(1);

export const money = (usd: number) => `$${usd.toFixed(2)}`;

export const count = (n: number) => n.toLocaleString("en-US");

// clock is a time of day in the browser's own zone, as the mockup shows it.
export function clock(iso: string): string {
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? "" : d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false });
}

// The ticket states afm's scheduler uses, with docs/ui's colours for each.
// Every pair passes 4.5:1.
const states: Record<string, { label: string; className: string }> = {
  planned: { label: "Planned", className: "bg-[#F3F4F6] text-[#374151]" },
  queued: { label: "Queued", className: "bg-[#F3F4F6] text-[#374151]" },
  building: { label: "Building", className: "bg-[#DBEAFE] text-[#1E40AF]" },
  review: { label: "In review", className: "bg-[#F3E8FF] text-[#6B21A8]" },
  done: { label: "Done", className: "bg-[#DCFCE7] text-[#166534]" },
  stalled: { label: "Stalled", className: "bg-[#FFEDD5] text-[#9A3412]" },
  held: { label: "Held", className: "bg-[#FEF9C3] text-[#854D0E]" },
  interrupted: { label: "Interrupted", className: "bg-[#FFEDD5] text-[#9A3412]" },
  closed: { label: "Closed", className: "bg-[#F3F4F6] text-[#374151]" },
  resumed: { label: "Resumed", className: "bg-[#DBEAFE] text-[#1E40AF]" },
  moved: { label: "Moved", className: "bg-[#F3F4F6] text-[#374151]" },
};

export function stateOf(state: string, merged: boolean) {
  if (merged) return { label: "Merged", className: "bg-[#DCFCE7] text-[#166534]" };
  return states[state] ?? { label: state, className: "bg-[#F3F4F6] text-[#374151]" };
}
