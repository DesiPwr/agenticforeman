import { post, thisPage, type Page } from "./page";
import type { MergeResult } from "./types";

// mergeAhead merges a ticket's pull request ahead of its merge order, with
// why, as afm merge --ahead-of-order does: it posts the existing
// POST /tickets/{key}/merge with the ahead_of_order the server's
// MergeOptions already takes. It sits outside the frozen API client so
// that client's calls stay as they are.
export function mergeAhead(key: string, run: number, why: string, page: Page = thisPage()): Promise<MergeResult> {
  // afm refuses a merge ahead of order that does not say who merged it,
  // and this call, unlike the feed's, is not given the browser's name by
  // the server: it is named as the server names other browser calls.
  return post<MergeResult>(`/tickets/${encodeURIComponent(key)}/merge?run=${encodeURIComponent(String(run))}`, { ahead_of_order: why, by: "afm ui" }, page);
}
