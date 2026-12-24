import type { FeedItem } from "@/api/types";

// kindLabels name each kind of item as the screen shows it; a kind the
// screen does not know is shown by its own name (the contract asks it to
// accept one).
const kindLabels: Record<string, string> = {
  decision: "Decision",
  answer_not_applied: "Answer to apply",
  criteria_edit: "Criteria to edit",
  question: "Question",
  message: "Message",
  plan: "Plan approval",
  merge: "Merge",
  review: "Review",
  stuck: "Stuck pull request",
  circular: "Circular wait",
  held: "Held ticket",
  stalled: "Stalled ticket",
  tracker: "Tracker filing",
  document: "New document version",
  base_red: "Base CI red",
  base_cancelled: "Base CI cancelled",
  github_limit: "GitHub limit",
  disk: "Disk",
  low_disk: "Low disk",
  usage_limit: "Usage limit",
  unplaced: "No project",
  pinned: "Pinned machine",
  setup: "Setup",
  connection: "Server down",
};

export const kindLabel = (kind: string) => kindLabels[kind] ?? kind;

// keyOf names an item across servers: ids are only unique on their own.
export const keyOf = (it: { server: string; id: string }) => `${it.server}/${it.id}`;

// serverLabel is how an item's server is named; "" is the one called.
export const serverLabel = (server: string, own?: string) => (server === "" || server === own ? "This server" : server);

// waited says how long an item has waited, in its largest unit.
export function waited(since: string | undefined, now: number): string | undefined {
  if (!since) return undefined;
  const mins = Math.max(Math.floor((now - new Date(since).getTime()) / 60_000), 0);
  if (mins < 1) return "Waiting under a minute";
  if (mins < 60) return `Waiting ${mins} min`;
  const hours = Math.floor(mins / 60);
  if (hours < 24) return `Waiting ${hours} h`;
  return `Waiting ${Math.floor(hours / 24)} d`;
}

export const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

// heading counts the items shown.
export const headingOf = (n: number) => (n === 0 ? "All clear" : `${n} ${n === 1 ? "thing needs" : "things need"} you`);

// isLocal says the item is on the server this page talks to, whose own
// pages (ticket, plan) can show it.
export const isLocal = (it: FeedItem, own?: string) => it.server === "" || it.server === own;
