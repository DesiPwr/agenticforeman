import type { WorkWait } from "@/api/work";

// took says a span of seconds the way a person reads it: 45s, 12m, 3h 5m,
// 2d 4h.
export function took(seconds: number): string {
  const s = Math.max(0, Math.round(seconds));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  if (h < 24) return m % 60 ? `${h}h ${m % 60}m` : `${h}h`;
  const d = Math.floor(h / 24);
  return h % 24 ? `${d}d ${h % 24}h` : `${d}d`;
}

// gb says bytes in gigabytes, one decimal.
export const gb = (bytes: number) => `${(bytes / 1e9).toFixed(1)} GB`;

export const pct = (x: number) => `${Math.round(x * 100)}%`;

// serverName names a server for a person: this one has no name of its own.
export const serverName = (s: string) => s || "this server";

const waitWords: Record<string, string> = {
  builder: "a free builder",
  plan: "the plan",
  ticket: "another ticket",
  you: "you",
  ci: "CI",
  approval: "an approval",
  merge: "your merge",
};

// waitsOn says what a ticket waits on; nothing while afm works on it.
export const waitsOn = (w?: WorkWait) => (w ? (waitWords[w] ?? w) : "");

// stepWords are the steps' names on the board, as a person says them.
const stepWords: Record<string, string> = {
  plan: "Plan",
  build: "Build",
  checks: "Checks",
  qa: "QA",
  review: "Review",
  ci: "CI",
  approval: "Approval",
  merge: "Merge",
  held: "Held",
  stalled: "Stalled",
  queued: "Queued",
};

export const stepName = (s: string) => stepWords[s] ?? s;

// runKey names a run across servers.
export const runKey = (server: string, run: number) => `${server}/${run}`;
