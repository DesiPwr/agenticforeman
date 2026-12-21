import { describe, expect, it } from "vitest";
import { createClient, type ApiClient } from "./client";

// The Go files that register afm serve's routes, read as text, so a call
// the page makes to a route the server does not serve fails here rather
// than as a 404 in front of a person.
const sources = import.meta.glob<string>(["../../../internal/api/*.go", "!../../../internal/api/*_test.go"], {
  query: "?raw",
  import: "default",
  eager: true,
});

// served is every "METHOD /pattern" the server registers.
function served(files: string[]): string[] {
  const out: string[] = [];
  for (const text of files) {
    for (const m of text.matchAll(/\bHandle(?:Func)?\("([A-Z]+) (\/[^"]*)"/g)) out.push(`${m[1]} ${m[2]}`);
  }
  return out;
}

// matches says whether a Go ServeMux pattern serves a path: {name} is one
// segment, {name...} the rest, {$} the end, and a trailing slash a prefix.
function matches(pattern: string, path: string): boolean {
  const want = pattern.split("/").slice(1);
  const got = (path.split("?")[0] ?? "").split("/").slice(1);
  for (const [i, w] of want.entries()) {
    if (/^\{\w+\.\.\.\}$/.test(w)) return true;
    if (w === "{$}") return i === got.length - 1 && got[i] === "";
    if (w === "" && i === want.length - 1) return true;
    const g = got[i];
    if (g === undefined || g === "") return false;
    if (!/^\{\w+\}$/.test(w) && w !== g) return false;
  }
  return got.length === want.length;
}

// every calls each method of the client once, so a method added later
// without a line here fails the coverage check below.
const every: Record<keyof ApiClient, (c: ApiClient) => Promise<unknown>> = {
  server: (c) => c.server(),
  setup: (c) => c.setup(),
  runs: (c) => c.runs(),
  runStatus: (c) => c.runStatus(),
  report: (c) => c.report(5),
  inbox: (c) => c.inbox(),
  dismissInbox: (c) => c.dismissInbox("4:DEV-1", { reason: "x" }),
  resources: (c) => c.resources(),
  projects: (c) => c.projects(),
  project: (c) => c.project("web app"),
  createProject: (c) => c.createProject({ name: "web", pack: "", options: { Repo: "/web", GitHubRepo: "o/web", Base: "main", Checks: [] } }),
  updateProject: (c) => c.updateProject("web", "naresh", {}),
  projectSettings: (c) => c.projectSettings("web"),
  setProjectSettings: (c) => c.setProjectSettings("web", "naresh", {}),
  projectHistory: (c) => c.projectHistory("web"),
  readyTickets: (c) => c.readyTickets("web", "DEV-10"),
  startRun: (c) => c.startRun({ ProjectName: "web" }),
  makePlan: (c) => c.makePlan({ Mode: "make", ProjectName: "web", Tickets: ["DEV-1"], Run: { ProjectName: "web" } }),
  stopRun: (c) => c.stopRun(5),
  continueRun: (c) => c.continueRun(5),
  ticket: (c) => c.ticket("DEV-1"),
  ticketTracker: (c) => c.ticketTracker("DEV-1"),
  ticketAgents: (c) => c.ticketAgents("DEV-1"),
  agentOutput: (c) => c.agentOutput("s-1"),
  runResources: (c) => c.runResources(),
  say: (c) => c.say("builder-1", "hi"),
  runPlan: (c) => c.runPlan(5),
  approvePlan: (c) => c.approvePlan(5),
  rejectPlan: (c) => c.rejectPlan(5, "no"),
  dismissPlan: (c) => c.dismissPlan(5),
  movePlanTicket: (c) => c.movePlanTicket(5, "DEV-50", "o/web"),
  decisions: (c) => c.decisions(5),
  openDecisions: (c) => c.openDecisions(),
  decision: (c) => c.decision(7),
  ticketDecisions: (c) => c.ticketDecisions("DEV-1"),
  answerDecision: (c) => c.answerDecision(7, { option: "1" }),
  askDecision: (c) => c.askDecision(7),
  merge: (c) => c.merge("DEV-1", 5),
  resume: (c) => c.resume("DEV-1", 5, {}),
  rework: (c) => c.rework("DEV-1", 5, { note: "x" }),
  runLog: (c) => c.runLog(5),
  tryStack: (c) => c.tryStack("web", () => {}),
  intakes: (c) => c.intakes(),
  intakeClauses: (c) => c.intakeClauses(3),
  startIntake: (c) => c.startIntake({ name: "prd", epic: "DEV-10", format: "markdown", text: "# 1" }),
  intakeStatus: (c) => c.intakeStatus(3),
  intakeLedger: (c) => c.intakeLedger(3),
  intakeDrafts: (c) => c.intakeDrafts(3),
  intakeDelta: (c) => c.intakeDelta(3),
  draftIntake: (c) => c.draftIntake(3, { repo: "web" }),
  editDraft: (c) => c.editDraft(3, "d 1", { title: "t", criteria: ["c"] }),
  dropDraft: (c) => c.dropDraft(3, "d1"),
  approveDraft: (c) => c.approveDraft(3, "d1"),
  approveIntake: (c) => c.approveIntake(3),
  follow: (c) => c.follow({ path: "/p/lookup.md", epic: "DEV-1", repo: "/r" }),
  following: (c) => c.following(),
  startEpic: (c) => c.startEpic({ epic: "SHOP-1", path: "/p/shop.md" }),
  epics: (c) => c.epics(),
  epic: (c) => c.epic("SHOP-1"),
  refreshEpic: (c) => c.refreshEpic("SHOP-1"),
  approveEpic: (c) => c.approveEpic("SHOP-1"),
  setEpicSettings: (c) => c.setEpicSettings("SHOP-1", { auto_apply: true }),
  restartEpic: (c) => c.restartEpic("SHOP-1"),
  buildEpic: (c) => c.buildEpic("SHOP-1", { project: "shop" }),
  approveEpicChange: (c) => c.approveEpicChange("SHOP-1", 4),
  dismissEpicChange: (c) => c.dismissEpicChange("SHOP-1", 4, "duplicate"),
  dismissEpicChanges: (c) => c.dismissEpicChanges("SHOP-1", "withdrawn"),
  epicMerges: (c) => c.epicMerges("SHOP-1"),
  mergeEpicPR: (c) => c.mergeEpicPR("SHOP-1", "SHOP-2"),
  mergeEpicReady: (c) => c.mergeEpicReady("SHOP-1", ["SHOP-2"]),
  home: (c) => c.home(),
  feed: (c) => c.feed(),
  feedAct: (c) => c.feedAct({ server: "", item: "plan:4", option: "approve" }),
  feedUndo: (c) => c.feedUndo("", "a1"),
  switches: (c) => c.switches(),
  setSwitch: (c) => c.setSwitch("merge_ready", false),
  connections: (c) => c.connections(true),
  inspectRepo: (c) => c.inspectRepo("github.com/o/web"),
  capacity: (c) => c.capacity(),
  workerResources: (c) => c.workerResources(),
  workerHistory: (c) => c.workerHistory("ann-mbp"),
  joinLink: (c) => c.joinLink(),
  makeJoinLink: (c) => c.makeJoinLink(),
  turnOffJoinLink: (c) => c.turnOffJoinLink(),
  setJoinLinkHours: (c) => c.setJoinLinkHours(12),
  workers: (c) => c.workers(),
  worker: (c) => c.worker("box"),
  approveWorker: (c) => c.approveWorker("box", { repos: ["o/web"] }),
  declineWorker: (c) => c.declineWorker("box", "no"),
  changeWorker: (c) => c.changeWorker("box", { servers: ["*"] }),
  removeWorker: (c) => c.removeWorker("box"),
  workerLinks: (c) => c.workerLinks(),
  workerPresence: (c) => c.workerPresence(),
  workerBoard: (c) => c.workerBoard(),
  workerPanel: (c) => c.workerPanel("box"),
  pauseWorker: (c) => c.pauseWorker("box"),
  drainWorker: (c) => c.drainWorker("box"),
  resumeWorker: (c) => c.resumeWorker("box"),
  removeImpact: (c) => c.removeImpact("box"),
  workerTimings: (c) => c.workerTimings("box"),
  work: (c) => c.work(),
  on: (c) => c.on("team").ticket("DEV-1", 7),
};

describe("the page's calls", () => {
  const routes = served(Object.values(sources));

  it("reads the server's routes", () => {
    expect(routes).toContain("GET /intake/{id}/status");
    expect(routes).toContain("POST /intake/{id}/drafts/{draft}/approve");
  });

  it("each go to a route the server serves", async () => {
    const calls: string[] = [];
    const fetch = async (url: string, init?: RequestInit) => {
      calls.push(`${init?.method ?? "GET"} ${url}`);
      return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
    };
    const client = createClient({ fetch, csrf: "t" });
    expect(Object.keys(every).sort()).toEqual(Object.keys(client).sort());
    for (const call of Object.values(every)) await call(client).catch(() => {});
    expect(calls).toHaveLength(Object.keys(every).length);
    const unserved = calls.filter((c) => {
      const [method, path] = c.split(" ") as [string, string];
      return !routes.some((r) => {
        const [m, p] = r.split(" ") as [string, string];
        return m === method && matches(p, path);
      });
    });
    expect(unserved).toEqual([]);
  });
});

describe("matches", () => {
  it.each([
    ["/intake/{id}/status", "/intake/3/status", true],
    ["/intake/{id}/status", "/intake/3", false],
    ["/intake", "/intake/3", false],
    ["/intake/{id}/drafts/{draft}", "/intake/3/drafts/d%201", true],
    ["/runs/{run}", "/runs/latest?run=1", true],
    ["/assets/", "/assets/app.js", true],
    ["/{$}", "/", true],
    ["/{$}", "/intake", false],
    ["/files/{rest...}", "/files/a/b", true],
  ])("%s serves %s: %s", (pattern, path, want) => {
    expect(matches(pattern, path)).toBe(want);
  });
});
