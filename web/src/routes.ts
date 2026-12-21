import { useEffect, useState } from "react";

// The pages, in the side menu's order: every feature afm shows has its
// home in one of the three (docs/ui/feature-map.md). Routes live in
// the address's hash, so the page is always served from / and never
// shadows an API path such as /inbox.
export const pages = [
  { slug: "needs", label: "Needs you" },
  { slug: "work", label: "Work" },
  { slug: "setup", label: "Setup" },
] as const;

export type Page = (typeof pages)[number];

export const href = (p: Page) => `#/${p.slug}`;

// pageOf is the page a hash names; an unknown one, or none, is Needs you.
export function pageOf(hash: string): Page {
  const slug = hash.replace(/^#\/?/, "").split(/[/?]/)[0];
  return pages.find((p) => p.slug === slug) ?? pages[0];
}

export type RunRef = number | "latest";

export interface TicketRoute {
  key: string;
  run: RunRef;
}

// WorkView is what Work opens in its side panel for the run picked: its
// architect decisions or its resources. epics scrolls to the epics.
export const workViews = ["decisions", "resources", "epics"] as const;
export type WorkView = (typeof workViews)[number];

export interface WorkPlace {
  run?: number;
  server?: string;
  view?: WorkView;
  ticket?: string;
  epic?: string;
}

const hashOf = (page: string, q: URLSearchParams) => {
  const s = q.toString();
  return s ? `#/${page}?${s}` : `#/${page}`;
};

// workHref is the Work screen with a run picked, a view or ticket open in
// its side panel, or an epic's panel open; server names the server that
// holds them when it is not this one.
export function workHref(o: WorkPlace = {}): string {
  const q = new URLSearchParams();
  if (o.ticket) q.set("ticket", o.ticket);
  if (o.epic) q.set("epic", o.epic);
  if (o.run) q.set("run", String(o.run));
  if (o.server) q.set("server", o.server);
  if (o.view) q.set("view", o.view);
  return hashOf("work", q);
}

// A ticket opens in Work's side panel, in the run given or its latest.
export const ticketHref = (key: string, run: RunRef = "latest", server?: string): string =>
  workHref({ ticket: key, ...(run !== "latest" && { run }), ...(server && { server }) });

// ticketRoute is the ticket a route names, or null when it names none. A
// route with no run means the latest.
export function ticketRoute(r: Route): TicketRoute | null {
  return r.ticket ? { key: r.ticket, run: r.run ?? "latest" } : null;
}

// ticketOf is the ticket a hash names, or null when it names none.
export const ticketOf = (hash: string): TicketRoute | null => ticketRoute(routeOf(hash));

// A run is Work filtered by it; its decisions and resources open beside.
export const runHref = (run: number, server?: string) => workHref({ run, server });
export const decisionsHref = (run?: number, server?: string) => workHref({ run, server, view: "decisions" });
export const resourcesHref = (run?: number, server?: string) => workHref({ run, server, view: "resources" });

// An epic opens in Work's side panel, with its menu: Build, History.
export const epicHref = (key: string, server?: string) => workHref({ epic: key, server });

// needsHref is Needs you with a run's full plan, an intake's drafts and
// changes, or an epic's drafts to review open in its side panel.
export function needsHref(o: { plan?: number; intake?: number; drafts?: string; server?: string } = {}): string {
  const q = new URLSearchParams();
  if (o.plan) q.set("plan", String(o.plan));
  if (o.intake) q.set("intake", String(o.intake));
  if (o.drafts) q.set("drafts", o.drafts);
  if (o.server) q.set("server", o.server);
  return hashOf("needs", q);
}

export const planHref = (run: number, server?: string) => needsHref({ plan: run, server });

// An intake (a version of a requirements document) opens in Needs you's
// side panel: its drafts to review and the clauses it changed.
export const intakeHref = (id: number, server?: string) => needsHref({ intake: id, server });

// draftsHref is an epic's drafts and changes to review, in Needs you.
export const draftsHref = (epic: string, server?: string) => needsHref({ drafts: epic, server });

// A Setup section is #/setup?section=<name>; Add a repo opens filled with
// a repository address as #/setup?section=repos&add=<address>. A
// project opens in Setup's side panel, as do a run's report and logs.
export function setupHref(section?: string, add?: string, more: { project?: string; run?: number; server?: string } = {}): string {
  const q = new URLSearchParams();
  if (section) q.set("section", section);
  if (add) q.set("add", add);
  if (more.project) q.set("project", more.project);
  if (more.run) q.set("run", String(more.run));
  if (more.server) q.set("server", more.server);
  return hashOf("setup", q);
}

export const projectHref = (name: string) => setupHref("repos", undefined, { project: name });

// newProjectHref opens Add a repo filled with a repo, for tickets drafted
// for a repo no kept project has.
export const newProjectHref = (repo: string) => setupHref("repos", repo);

// A run's morning report and its logs are Setup's; no run is the latest.
export const reportHref = (run?: number, server?: string) => setupHref("reports", undefined, { run, server });
export const logsHref = (run?: number, server?: string) => setupHref("logs", undefined, { run, server });

// Route is where the address points: a page, and the run, view, ticket,
// epic, plan, intake, project or Setup section it names.
export interface Route {
  page: Page;
  run?: number;
  server?: string;
  view?: WorkView;
  ticket?: string;
  epic?: string;
  // plan is the run whose full plan Needs you shows, intake the intake
  // whose drafts and changes it shows.
  plan?: number;
  intake?: number;
  drafts?: string;
  project?: string;
  // section is the Setup section shown first, and addRepo the address
  // Add a repo is filled with.
  section?: string;
  addRepo?: string;
}

const positive = (v: string | null | undefined): number | undefined => {
  if (v === null || v === undefined || v === "") return undefined;
  const n = Number(v);
  return Number.isInteger(n) && n > 0 ? n : undefined;
};

const text = (v: string | null): string | undefined => (v ? v : undefined);

export function routeOf(hash: string): Route {
  const query = hash.replace(/^#\/?/, "").split("?")[1] ?? "";
  const q = new URLSearchParams(query);
  const page = pageOf(hash);
  const out: Route = { page };
  const put = (r: Partial<Route>) => {
    for (const [k, v] of Object.entries(r)) if (v !== undefined) Object.assign(out, { [k]: v });
  };
  if (page.slug === "work") {
    const view = q.get("view");
    put({ run: positive(q.get("run")), server: text(q.get("server")), ticket: text(q.get("ticket")), epic: text(q.get("epic")), view: workViews.find((v) => v === view) });
  }
  if (page.slug === "needs") {
    put({ plan: positive(q.get("plan")), intake: positive(q.get("intake")), drafts: text(q.get("drafts")), server: text(q.get("server")) });
  }
  if (page.slug === "setup") {
    put({
      section: text(q.get("section")),
      addRepo: text(q.get("add")),
      project: text(q.get("project")),
      run: positive(q.get("run")),
      server: text(q.get("server")),
    });
  }
  return out;
}

// redirectOf is the new home of what an old page's address showed,
// or undefined for an address that is already one of the three
// pages'. Links kept in bookmarks, chat and older servers' pages still land.
export function redirectOf(hash: string): string | undefined {
  const [path = "", query = ""] = hash.replace(/^#\/?/, "").split("?");
  const [slug = "", rest, third] = path.split("/");
  const q = new URLSearchParams(query);
  const run = positive(rest) ?? positive(q.get("run"));
  switch (slug) {
    case "home":
    case "inbox":
      return "#/needs";
    case "runs":
      return workHref({ run });
    case "tickets":
      return rest ? ticketHref(decodeURIComponent(rest), positive(q.get("run")) ?? "latest") : "#/work";
    case "plans":
      return run ? planHref(run) : "#/needs";
    case "decisions":
      return decisionsHref(run);
    case "resources":
      return resourcesHref(run);
    case "reports":
      return reportHref(run);
    case "logs":
      return logsHref(run);
    case "intake":
      if (rest === "epic" && third) return epicHref(decodeURIComponent(third));
      if (positive(rest)) return intakeHref(Number(rest));
      return workHref({ view: "epics" });
    case "projects":
      if (rest) return projectHref(decodeURIComponent(rest));
      return q.get("new") ? newProjectHref(q.get("new") ?? "") : setupHref("repos");
    default:
      return undefined;
  }
}

// useRoute is the route the address names. An old page's address is first
// replaced by its new home, so Back does not return to it.
export function useRoute(): Route {
  const [route, setRoute] = useState(() => routeOf(moved(window.location.hash)));
  useEffect(() => {
    const on = () => setRoute(routeOf(moved(window.location.hash)));
    window.addEventListener("hashchange", on);
    return () => window.removeEventListener("hashchange", on);
  }, []);
  return route;
}

// moved replaces an old page's address in place, and is the address to read.
function moved(hash: string): string {
  const to = redirectOf(hash);
  if (to === undefined) return hash;
  window.history.replaceState(null, "", to);
  return to;
}
