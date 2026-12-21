import { describe, expect, it } from "vitest";
import {
  decisionsHref,
  draftsHref,
  epicHref,
  intakeHref,
  logsHref,
  newProjectHref,
  pageOf,
  pages,
  planHref,
  projectHref,
  redirectOf,
  reportHref,
  resourcesHref,
  routeOf,
  runHref,
  setupHref,
  ticketHref,
  ticketOf,
  workHref,
} from "./routes";

describe("the menu", () => {
  it("is Needs you, Work and Setup, and nothing else", () => {
    expect(pages.map((p) => p.label)).toEqual(["Needs you", "Work", "Setup"]);
  });

  it("is Needs you for no hash or an unknown one", () => {
    expect(pageOf("").slug).toBe("needs");
    expect(pageOf("#/nowhere").slug).toBe("needs");
  });
});

describe("ticket routes", () => {
  it("opens a ticket in Work's side panel, with its run and server", () => {
    expect(ticketHref("DEV-12", 4)).toBe("#/work?ticket=DEV-12&run=4");
    expect(ticketHref("DEV-12")).toBe("#/work?ticket=DEV-12");
    expect(ticketHref("DEV-12", 4, "team")).toBe("#/work?ticket=DEV-12&run=4&server=team");
  });

  it("reads the ticket back", () => {
    expect(ticketOf(ticketHref("DEV-12", 4))).toEqual({ key: "DEV-12", run: 4 });
    expect(ticketOf(ticketHref("XY 1"))).toEqual({ key: "XY 1", run: "latest" });
    expect(ticketOf("#/work")).toBeNull();
    expect(routeOf(ticketHref("DEV-12", 4, "team")).server).toBe("team");
  });
});

describe("new homes", () => {
  it.each([
    [runHref(3), { slug: "work", run: 3 }],
    [decisionsHref(4), { slug: "work", run: 4, view: "decisions" }],
    [resourcesHref(2), { slug: "work", run: 2, view: "resources" }],
    [epicHref("SHOP-1"), { slug: "work", epic: "SHOP-1" }],
    [epicHref("a b", "team"), { slug: "work", epic: "a b", server: "team" }],
    [workHref({ view: "epics" }), { slug: "work", view: "epics" }],
    ["#/work?run=x&view=nope", { slug: "work" }],
    [planHref(7), { slug: "needs", plan: 7 }],
    [planHref(7, "team"), { slug: "needs", plan: 7, server: "team" }],
    [intakeHref(12), { slug: "needs", intake: 12 }],
    [draftsHref("SHOP-1", "team"), { slug: "needs", drafts: "SHOP-1", server: "team" }],
    ["#/needs?plan=0", { slug: "needs" }],
    [projectHref("my.app"), { slug: "setup", section: "repos", project: "my.app" }],
    [newProjectHref("acme/web"), { slug: "setup", section: "repos", addRepo: "acme/web" }],
    [reportHref(4), { slug: "setup", section: "reports", run: 4 }],
    [reportHref(), { slug: "setup", section: "reports" }],
    [logsHref(2), { slug: "setup", section: "logs", run: 2 }],
  ])("%s", (hash, want) => {
    const r = routeOf(hash);
    const got: Record<string, unknown> = { slug: r.page.slug };
    for (const k of ["run", "server", "view", "ticket", "epic", "plan", "intake", "drafts", "project", "section", "addRepo"] as const) {
      if (r[k] !== undefined) got[k] = r[k];
    }
    expect(got).toEqual(want);
  });

  it("names a Setup section and the address Add a repo is filled with", () => {
    expect(setupHref("repos", "acme/gadgets")).toBe("#/setup?section=repos&add=acme%2Fgadgets");
    expect(setupHref()).toBe("#/setup");
  });
});

describe("old page addresses redirect to the new home of what they showed", () => {
  it.each([
    ["#/home", "#/needs"],
    ["#/inbox", "#/needs"],
    ["#/plans", "#/needs"],
    ["#/plans/5", "#/needs?plan=5"],
    ["#/plans?run=5", "#/needs?plan=5"],
    ["#/intake/3", "#/needs?intake=3"],
    ["#/runs", "#/work"],
    ["#/runs/3", "#/work?run=3"],
    ["#/runs/x", "#/work"],
    ["#/tickets/DEV-12", "#/work?ticket=DEV-12"],
    ["#/tickets/DEV-12?run=4", "#/work?ticket=DEV-12&run=4"],
    ["#/tickets/DEV%2012?run=latest", "#/work?ticket=DEV+12"],
    ["#/decisions", "#/work?view=decisions"],
    ["#/decisions?run=4", "#/work?run=4&view=decisions"],
    ["#/resources", "#/work?view=resources"],
    ["#/resources?run=4", "#/work?run=4&view=resources"],
    ["#/intake", "#/work?view=epics"],
    ["#/intake/history", "#/work?view=epics"],
    ["#/intake/epic/SHOP-1", "#/work?epic=SHOP-1"],
    ["#/intake/epic/a%20b", "#/work?epic=a+b"],
    ["#/reports", "#/setup?section=reports"],
    ["#/reports?run=3", "#/setup?section=reports&run=3"],
    ["#/logs", "#/setup?section=logs"],
    ["#/logs?run=3", "#/setup?section=logs&run=3"],
    ["#/projects", "#/setup?section=repos"],
    ["#/projects/acme", "#/setup?section=repos&project=acme"],
    ["#/projects?new=acme%2Fweb", "#/setup?section=repos&add=acme%2Fweb"],
  ])("%s goes to %s", (old, want) => {
    expect(redirectOf(old)).toBe(want);
  });

  it.each(["", "#/needs", "#/work", "#/work?run=3", "#/setup?section=repos", "#/nowhere"])("leaves %s where it is", (hash) => {
    expect(redirectOf(hash)).toBeUndefined();
  });
});
