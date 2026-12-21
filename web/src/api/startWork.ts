import { post, thisPage, type Page } from "./page";

// StartRequest is + Start work: ticket keys, an epic key, or a document
// with its epic's key, as POST /start takes them.
export interface StartRequest {
  tickets?: string[];
  epic?: string;
  path?: string;
}

// StartResult is the work afm started: the server it picked by name ("" or
// this server's own name for this one), the epic it started or read, and
// what it did.
export interface StartResult {
  server: string;
  epic?: string;
  result: string;
}

// startWork asks afm to start work on whichever server keeps it: POST
// /start picks the server whose kept project tracks the keys' team. It
// sits outside the frozen API client, so that client's calls stay as they
// are.
export function startWork(r: StartRequest, page: Page = thisPage()): Promise<StartResult> {
  return post<StartResult>("/start", r, page);
}
