import type {
  AgentSession,
  Clause,
  CreateResult,
  DismissOptions,
  DismissResult,
  Draft,
  DraftEdit,
  Epic,
  EpicApproval,
  EpicBuildOptions,
  EpicDismissal,
  EpicMergeAll,
  EpicMerges,
  EpicRow,
  Feed,
  FeedAction,
  FeedActRequest,
  Followed,
  FollowRequest,
  Home,
  InboxItem,
  IntakeDelta,
  IntakeDoc,
  IntakeDraftResult,
  IntakeLedger,
  IntakeRequest,
  IntakeStatus,
  LogPage,
  LogQuery,
  MergeResult,
  Message,
  NewProject,
  OutputPage,
  PersonDecision,
  PlanDecision,
  PlanMake,
  PlanResult,
  PlanView,
  Project,
  ProjectChange,
  ProjectEdit,
  ReadyList,
  Report,
  ResumeOptions,
  ResumeResult,
  ReworkOptions,
  ReworkResult,
  Run,
  RunResources,
  RunStart,
  RunSummary,
  Sample,
  ServerInfo,
  Settings,
  SetupReport,
  Status,
  Ticket,
  TrackerTicket,
  TryResult,
  TryStep,
} from "./types";
import type { Capacity, Connection, JoinLink, RepoInspection, Switch, WorkerAllowance, WorkerMachine } from "./setup";
import type { MachinePresence, WorkerHistory, WorkerLinkList, WorkerResources } from "./workers";
import type { WorkerImpact, WorkerPanel, WorkerRow, WorkerTimings } from "./fleet";
import type { Work } from "./work";

// Fetch is window.fetch, or a test's stand-in for it.
export type Fetch = (url: string, init?: RequestInit) => Promise<Response>;

// The header a browser call that changes something carries. afm serve
// writes its value into the page, where no other site can read it.
export const csrfHeader = "X-AFM-CSRF";
const placeholder = "__AFM_CSRF__";

// ApiError is a refused call, with the server's message. 401 means the
// browser is not signed in. A refused value names its field, and why.
export class ApiError extends Error {
  readonly status: number;
  readonly field?: string;
  readonly reason?: string;
  constructor(status: number, message: string, field?: string, reason?: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.field = field;
    this.reason = reason;
  }
}

// SettingsEdit names the settings a PUT changes. A value is sent as typed,
// so the server, not the page, says what is wrong with it.
export type SettingsEdit = Partial<Record<keyof Settings, string | number>>;

export interface ApiClient {
  server(): Promise<ServerInfo>;
  // setup is the server's setup; onProgress is told the report each time
  // a row's check ends, before the whole of it arrives.
  setup(onProgress?: (r: SetupReport) => void): Promise<SetupReport>;
  runs(): Promise<RunSummary[]>;
  runStatus(run?: number | "latest"): Promise<Status>;
  report(run: number | "latest"): Promise<Report>;
  inbox(run?: number | "latest"): Promise<InboxItem[]>;
  // dismissInbox takes a held or stalled ticket's item out of the inbox,
  // by its id, for the reason given.
  dismissInbox(id: string, o: DismissOptions): Promise<DismissResult>;
  resources(run?: number | "latest"): Promise<Sample>;
  projects(): Promise<Project[]>;
  project(name: string): Promise<Project>;
  createProject(p: NewProject): Promise<Project>;
  updateProject(name: string, by: string, edit: ProjectEdit): Promise<Project>;
  projectSettings(name: string): Promise<Settings>;
  setProjectSettings(name: string, by: string, edit: SettingsEdit): Promise<Settings>;
  projectHistory(name: string): Promise<ProjectChange[]>;
  // readyTickets lists a project's ready tickets, of epic when given.
  readyTickets(name: string, epic?: string): Promise<ReadyList>;
  startRun(o: RunStart): Promise<Run>;
  // makePlan plans picked tickets for a person to approve; it answers once
  // the architect is done, which takes minutes.
  makePlan(o: PlanMake): Promise<PlanResult>;
  stopRun(run: number | "latest"): Promise<Run>;
  // continueRun continues a stopped run where it was, with the options it
  // started with.
  continueRun(run: number): Promise<Run>;
  ticket(key: string, run?: number | "latest"): Promise<Ticket>;
  ticketTracker(key: string, run?: number | "latest"): Promise<TrackerTicket>;
  ticketAgents(key: string, run?: number | "latest"): Promise<AgentSession[]>;
  agentOutput(session: string, after?: number): Promise<OutputPage>;
  runResources(run?: number | "latest"): Promise<RunResources>;
  say(agent: string, body: string, run?: number | "latest"): Promise<Message>;
  runPlan(run: number): Promise<PlanView>;
  // split, for a plan proposing a foundation, approves it with the split
  // or without it.
  approvePlan(run: number, split?: "with" | "without"): Promise<PlanView>;
  rejectPlan(run: number, reason: string): Promise<PlanView>;
  dismissPlan(run: number): Promise<PlanView>;
  movePlanTicket(run: number, ticket: string, repo: string): Promise<PlanView>;
  decisions(run: number | "latest"): Promise<PlanDecision[]>;
  // Decisions put to a person: every run's open ones, one by id, those
  // that affect a ticket, and a person's answer to one.
  openDecisions(): Promise<PersonDecision[]>;
  decision(id: number): Promise<PersonDecision>;
  ticketDecisions(key: string): Promise<PersonDecision[]>;
  answerDecision(id: number, a: { option: string; note?: string }): Promise<PersonDecision>;
  // askDecision files an open decision as a question ticket in the pack's
  // tracker; one already asked there is named, not filed again. title is
  // the one-line question its ticket is titled with, for a decision whose
  // asker wrote none (needs_title).
  askDecision(id: number, title?: string): Promise<PersonDecision>;
  merge(key: string, run: number): Promise<MergeResult>;
  resume(key: string, run: number | "latest", o: ResumeOptions): Promise<ResumeResult>;
  // rework sends a ticket's open pull request back to its builder with a
  // note; afm refuses one merged, closed or not open.
  rework(key: string, run: number | "latest", o: ReworkOptions): Promise<ReworkResult>;
  runLog(run: number | "latest", q?: LogQuery): Promise<LogPage>;
  // tryStack tries a kept project's ticket stack, calling onStep as each
  // step starts and ends. Aborting signal hangs up, and the server then
  // tears the stack down.
  tryStack(project: string, onStep: (s: TryStep) => void, signal?: AbortSignal): Promise<TryResult>;
  // Intake: the stored requirements documents, one's clauses, starting
  // one, its stage, ledger and drafts, reviewing and drafting it for a
  // repo, and a person's word on each draft. Planning the created tickets
  // is startRun with the epic as project and their keys as tickets.
  intakes(): Promise<IntakeDoc[]>;
  intakeClauses(id: number): Promise<Clause[]>;
  startIntake(r: IntakeRequest): Promise<IntakeDoc>;
  intakeStatus(id: number): Promise<IntakeStatus>;
  intakeLedger(id: number): Promise<IntakeLedger>;
  intakeDrafts(id: number): Promise<Draft[]>;
  intakeDelta(id: number): Promise<IntakeDelta>;
  draftIntake(id: number, r: { repo?: string }): Promise<IntakeDraftResult>;
  editDraft(id: number, draft: string, edit: DraftEdit): Promise<Draft>;
  dropDraft(id: number, draft: string): Promise<Draft>;
  approveDraft(id: number, draft: string): Promise<Draft>;
  // approveIntake approves every draft still waiting, leaving dropped and
  // approved ones as they are, then creates the approved ones.
  approveIntake(id: number): Promise<CreateResult>;
  // Followed documents: start following one in a git working copy on the
  // server's machine, which reads it once, and list them.
  follow(r: FollowRequest): Promise<Followed>;
  following(): Promise<Followed[]>;
  // Epics: start one from its key and its document's path, list them, read
  // one's page, approve every draft and change it waits on, set whether its
  // changes apply without asking, and follow a stopped one again.
  // approveEpicChange approves one change a new version proposes, as
  // approve all does: a change for a new clause gets a draft to carry it.
  // existing starts an epic whose tickets exist already: its PRD is taken
  // in as their baseline, neither reviewed nor drafted.
  startEpic(r: { epic: string; path: string; existing?: boolean }): Promise<Epic>;
  epics(): Promise<EpicRow[]>;
  epic(key: string): Promise<Epic>;
  // refreshEpic is epic with its tickets' statuses read from the tracker now.
  refreshEpic(key: string): Promise<Epic>;
  approveEpic(key: string): Promise<EpicApproval>;
  setEpicSettings(key: string, s: { auto_apply: boolean }): Promise<Epic>;
  restartEpic(key: string): Promise<Epic>;
  // buildEpic plans the epic's tickets to build as one run, for a person
  // to approve; options are read only for its first build.
  buildEpic(key: string, o: Partial<EpicBuildOptions>): Promise<Epic>;
  approveEpicChange(key: string, id: number): Promise<EpicApproval>;
  // dismissEpicChange closes one change without applying it, and
  // dismissEpicChanges every one; nothing is written to the tracker.
  dismissEpicChange(key: string, id: number, reason: string): Promise<EpicDismissal>;
  dismissEpicChanges(key: string, reason: string): Promise<EpicDismissal>;
  // epicMerges is the epic's Ready to merge. mergeEpicPR merges one ready
  // pull request, and mergeEpicReady the ready ones listed, in build order,
  // stopping at the first that fails; both only after the person confirmed.
  epicMerges(key: string): Promise<EpicMerges>;
  mergeEpicPR(key: string, ticket: string): Promise<MergeResult>;
  mergeEpicReady(key: string, tickets: string[]): Promise<EpicMergeAll>;
  // home is the first page: every epic with what needs a person, and the
  // week's plan usage now.
  home(): Promise<Home>;
  // feed is the operator feed of every named server; feedAct
  // takes an item's option on the server that holds it, and feedUndo
  // undoes a pending action there, inside its window.
  feed(): Promise<Feed>;
  feedAct(req: FeedActRequest): Promise<FeedAction>;
  feedUndo(server: string, action: string): Promise<FeedAction>;
  // The Setup screen: the switches for what afm does without
  // asking, the connections (checked now when fresh), a repository read
  // for a new project, and capacity with every server.
  switches(): Promise<Switch[]>;
  setSwitch(name: string, on: boolean): Promise<Switch>;
  connections(fresh?: boolean): Promise<Connection[]>;
  inspectRepo(address: string): Promise<RepoInspection>;
  capacity(): Promise<Capacity>;
  // workerResources lists the worker machines with their latest figures,
  // and workerHistory is one machine's figures over the last hours.
  workerResources(): Promise<WorkerResources[]>;
  workerHistory(name: string, hours?: number): Promise<WorkerHistory>;
  // Worker machines: the join link, which a new one turns off;
  // the machines with their recommendations; approving, declining,
  // changing and removing one.
  joinLink(): Promise<JoinLink>;
  makeJoinLink(): Promise<JoinLink>;
  turnOffJoinLink(): Promise<JoinLink>;
  setJoinLinkHours(hours: number): Promise<JoinLink>;
  workers(): Promise<WorkerMachine[]>;
  worker(name: string): Promise<WorkerMachine>;
  approveWorker(name: string, a: WorkerAllowance): Promise<WorkerMachine>;
  declineWorker(name: string, why: string): Promise<WorkerMachine>;
  changeWorker(name: string, c: WorkerAllowance): Promise<WorkerMachine>;
  removeWorker(name: string): Promise<WorkerMachine>;
  // workerLinks are the links to worker machines and the conductor's own.
  workerLinks(): Promise<WorkerLinkList>;
  // workerPresence is each worker machine's state, since when and why,
  // and the work taken back from it.
  workerPresence(): Promise<MachinePresence[]>;
  // Setup's remote resources screens: the machines as rows, a
  // machine's panel, pausing, draining and resuming one, what removing one
  // affects, and step timings ("" for every machine's).
  workerBoard(): Promise<WorkerRow[]>;
  workerPanel(name: string): Promise<WorkerPanel>;
  pauseWorker(name: string): Promise<WorkerRow>;
  drainWorker(name: string): Promise<WorkerRow>;
  resumeWorker(name: string): Promise<WorkerRow>;
  removeImpact(name: string): Promise<WorkerImpact>;
  workerTimings(name: string): Promise<WorkerTimings>;
  // work is the Work screen of every named server.
  work(): Promise<Work>;
  // on is a client for the named server, called through this one's
  // /servers/<name>; "" is this client.
  on(server: string): ApiClient;
}

// The log lines one call asks for: a screenful a person can read.
export const logPageSize = 100;

function logQuery(q: LogQuery): string {
  const p = new URLSearchParams({ limit: String(logPageSize) });
  if (q.after) p.set("after", String(q.after));
  if (q.level) p.set("level", q.level);
  if (q.ticket) p.set("ticket", q.ticket);
  return `?${p.toString()}`;
}

// readCsrf is the header value afm serve wrote into the page, or "" in a
// page it did not fill in.
export function readCsrf(doc: Document): string {
  const v = doc.querySelector<HTMLMetaElement>('meta[name="afm-csrf"]')?.content ?? "";
  return v === placeholder ? "" : v;
}

// serverBase is the path another named server's calls go through.
export const serverBase = (server: string) => (server ? `/servers/${encodeURIComponent(server)}` : "");

// createClient calls afm's API on the page's own server, signed in by the
// browser's cookie; with a base, every call goes under it.
export function createClient({ fetch: raw, csrf, base = "" }: { fetch: Fetch; csrf: string; base?: string }): ApiClient {
  const fetch: Fetch = (url, init) => raw(base + url, init);
  async function call<T>(method: "GET" | "POST" | "PUT" | "DELETE", path: string, body?: unknown): Promise<T> {
    const headers: Record<string, string> = { Accept: "application/json" };
    if (method !== "GET") headers[csrfHeader] = csrf;
    const init: RequestInit = { method, headers, credentials: "same-origin" };
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(body);
    }
    const res = await fetch(path, init);
    if (!res.ok) throw await refusal(res);
    return (await res.json()) as T;
  }
  const q = (run: number | "latest") => `?run=${encodeURIComponent(String(run))}`;
  const t = (key: string) => `/tickets/${encodeURIComponent(key)}`;
  const p = (name: string) => `/projects/${encodeURIComponent(name)}`;
  const d = (id: number, draft: string) => `/intake/${id}/drafts/${encodeURIComponent(draft)}`;
  const e = (key: string) => `/epics/${encodeURIComponent(key)}`;
  const w = (name: string) => `/workers/${encodeURIComponent(name)}`;
  const self: ApiClient = {
    server: () => call<ServerInfo>("GET", "/server"),
    setup: async (onProgress) => {
      const res = await fetch("/setup/stream", { method: "GET", headers: { Accept: "text/event-stream" }, credentials: "same-origin" });
      if (!res.ok) throw await refusal(res);
      return readSetup(res, onProgress ?? (() => undefined));
    },
    runs: () => call<RunSummary[]>("GET", "/runs"),
    runStatus: (run = "latest") => call<Status>("GET", `/runs/${run}`),
    report: (run) => call<Report>("GET", `/runs/${run}/report`),
    inbox: (run = "latest") => call<InboxItem[]>("GET", `/inbox${q(run)}`),
    dismissInbox: (id, o) => call<DismissResult>("POST", `/inbox/${encodeURIComponent(id)}/dismiss`, o),
    resources: (run = "latest") => call<Sample>("GET", `/resources${q(run)}`),
    projects: () => call<Project[]>("GET", "/projects"),
    project: (name) => call<Project>("GET", p(name)),
    createProject: (np) => call<Project>("POST", "/projects", np),
    updateProject: (name, by, edit) => call<Project>("PUT", p(name), { by, ...edit }),
    projectSettings: (name) => call<Settings>("GET", `${p(name)}/settings`),
    setProjectSettings: (name, by, edit) => call<Settings>("PUT", `${p(name)}/settings`, { by, ...edit }),
    projectHistory: (name) => call<ProjectChange[]>("GET", `${p(name)}/history`),
    readyTickets: (name, epic) => call<ReadyList>("GET", `${p(name)}/ready${epic ? `?epic=${encodeURIComponent(epic)}` : ""}`),
    startRun: (o) => call<Run>("POST", "/runs", o),
    makePlan: (o) => call<PlanResult>("POST", "/plans", o),
    stopRun: (run) => call<Run>("POST", `/runs/${run}/stop`),
    continueRun: (run) => call<Run>("POST", `/runs/${run}/continue`),
    ticket: (key, run = "latest") => call<Ticket>("GET", `${t(key)}${q(run)}`),
    ticketTracker: (key, run = "latest") => call<TrackerTicket>("GET", `${t(key)}/tracker${q(run)}`),
    ticketAgents: (key, run = "latest") => call<AgentSession[]>("GET", `${t(key)}/agents${q(run)}`),
    agentOutput: (session, after = 0) =>
      call<OutputPage>("GET", `/agents/${encodeURIComponent(session)}/output?after=${after}&limit=1000`),
    runResources: (run = "latest") => call<RunResources>("GET", `/runs/${run}/resources`),
    say: (agent, body, run = "latest") => call<Message>("POST", `/agents/${encodeURIComponent(agent)}/messages${q(run)}`, { body }),
    runPlan: (run) => call<PlanView>("GET", `/runs/${run}/plan`),
    approvePlan: (run, split) => call<PlanView>("POST", `/runs/${run}/plan/approve`, split ? { split } : undefined),
    rejectPlan: (run, reason) => call<PlanView>("POST", `/runs/${run}/plan/reject`, { reason }),
    dismissPlan: (run) => call<PlanView>("POST", `/runs/${run}/plan/dismiss`),
    movePlanTicket: (run, ticket, repo) => call<PlanView>("POST", `/runs/${run}/plan/tickets/${encodeURIComponent(ticket)}/repo`, { repo }),
    decisions: (run) => call<PlanDecision[]>("GET", `/runs/${run}/decisions`),
    openDecisions: () => call<PersonDecision[]>("GET", "/decisions/open"),
    decision: (id) => call<PersonDecision>("GET", `/decisions/${id}`),
    ticketDecisions: (key) => call<PersonDecision[]>("GET", `${t(key)}/decisions`),
    answerDecision: (id, a) => call<PersonDecision>("POST", `/decisions/${id}/answer`, a),
    askDecision: (id, title) => call<PersonDecision>("POST", `/decisions/${id}/ask`, title ? { title } : undefined),
    merge: (key, run) => call<MergeResult>("POST", `${t(key)}/merge${q(run)}`),
    resume: (key, run, o) => call<ResumeResult>("POST", `${t(key)}/resume${q(run)}`, o),
    rework: (key, run, o) => call<ReworkResult>("POST", `${t(key)}/rework${q(run)}`, o),
    runLog: (run, lq = {}) => call<LogPage>("GET", `/runs/${run}/log${logQuery(lq)}`),
    intakes: () => call<IntakeDoc[]>("GET", "/intake"),
    intakeClauses: (id) => call<Clause[]>("GET", `/intake/${id}/clauses`),
    startIntake: (r) => call<IntakeDoc>("POST", "/intake", r),
    intakeStatus: (id) => call<IntakeStatus>("GET", `/intake/${id}/status`),
    intakeLedger: (id) => call<IntakeLedger>("GET", `/intake/${id}/ledger`),
    intakeDrafts: (id) => call<Draft[]>("GET", `/intake/${id}/drafts`),
    intakeDelta: (id) => call<IntakeDelta>("GET", `/intake/${id}/delta`),
    draftIntake: (id, r) => call<IntakeDraftResult>("POST", `/intake/${id}/draft`, r),
    editDraft: (id, draft, edit) => call<Draft>("PUT", d(id, draft), edit),
    dropDraft: (id, draft) => call<Draft>("POST", `${d(id, draft)}/drop`),
    approveDraft: (id, draft) => call<Draft>("POST", `${d(id, draft)}/approve`),
    approveIntake: (id) => call<CreateResult>("POST", `/intake/${id}/approve`, {}),
    follow: (r) => call<Followed>("POST", "/intake/follow", r),
    following: () => call<Followed[]>("GET", "/intake/following"),
    startEpic: (r) => call<Epic>("POST", "/epics", r),
    epics: () => call<EpicRow[]>("GET", "/epics"),
    epic: (key) => call<Epic>("GET", e(key)),
    refreshEpic: (key) => call<Epic>("POST", `${e(key)}/refresh`),
    approveEpic: (key) => call<EpicApproval>("POST", `${e(key)}/approve`, {}),
    setEpicSettings: (key, s) => call<Epic>("PUT", `${e(key)}/settings`, s),
    restartEpic: (key) => call<Epic>("POST", `${e(key)}/restart`, {}),
    buildEpic: (key, o) => call<Epic>("POST", `${e(key)}/build`, o),
    approveEpicChange: (key, id) => call<EpicApproval>("POST", `${e(key)}/changes/${id}/approve`, {}),
    dismissEpicChange: (key, id, reason) => call<EpicDismissal>("POST", `${e(key)}/changes/${id}/dismiss`, { reason }),
    dismissEpicChanges: (key, reason) => call<EpicDismissal>("POST", `${e(key)}/changes/dismiss`, { reason }),
    epicMerges: (key) => call<EpicMerges>("GET", `${e(key)}/merges`),
    mergeEpicPR: (key, ticket) => call<MergeResult>("POST", `${e(key)}/merges/${encodeURIComponent(ticket)}`, { confirm: true }),
    mergeEpicReady: (key, tickets) => call<EpicMergeAll>("POST", `${e(key)}/merges`, { confirm: true, tickets }),
    home: () => call<Home>("GET", "/home"),
    feed: () => call<Feed>("GET", "/feed"),
    feedAct: (req) => call<FeedAction>("POST", "/feed/act", req),
    feedUndo: (server, action) => call<FeedAction>("POST", "/feed/undo", { server, action }),
    switches: () => call<Switch[]>("GET", "/switches"),
    setSwitch: (name, on) => call<Switch>("PUT", `/switches/${encodeURIComponent(name)}`, { on }),
    connections: (fresh = false) => call<Connection[]>("GET", fresh ? "/connections?fresh=1" : "/connections"),
    inspectRepo: (address) => call<RepoInspection>("POST", "/repos/inspect", { address }),
    capacity: () => call<Capacity>("GET", "/capacity"),
    workerResources: () => call<WorkerResources[]>("GET", "/workers/resources"),
    workerHistory: (name, hours = 24) => call<WorkerHistory>("GET", `${w(name)}/resources?hours=${hours}`),
    joinLink: () => call<JoinLink>("GET", "/workers/link"),
    makeJoinLink: () => call<JoinLink>("POST", "/workers/link", {}),
    turnOffJoinLink: () => call<JoinLink>("DELETE", "/workers/link", {}),
    setJoinLinkHours: (hours) => call<JoinLink>("PUT", "/workers/link", { hours }),
    workers: () => call<WorkerMachine[]>("GET", "/workers"),
    worker: (name) => call<WorkerMachine>("GET", w(name)),
    approveWorker: (name, a) => call<WorkerMachine>("POST", `${w(name)}/approve`, a),
    declineWorker: (name, why) => call<WorkerMachine>("POST", `${w(name)}/decline`, { why }),
    changeWorker: (name, c) => call<WorkerMachine>("PUT", w(name), c),
    removeWorker: (name) => call<WorkerMachine>("DELETE", w(name), {}),
    workerLinks: () => call<WorkerLinkList>("GET", "/workers/links"),
    workerPresence: () => call<MachinePresence[]>("GET", "/workers/presence"),
    workerBoard: () => call<WorkerRow[]>("GET", "/workers/board"),
    workerPanel: (name) => call<WorkerPanel>("GET", `${w(name)}/panel`),
    pauseWorker: (name) => call<WorkerRow>("POST", `${w(name)}/pause`, {}),
    drainWorker: (name) => call<WorkerRow>("POST", `${w(name)}/drain`, {}),
    resumeWorker: (name) => call<WorkerRow>("POST", `${w(name)}/resume`, {}),
    removeImpact: (name) => call<WorkerImpact>("GET", `${w(name)}/impact`),
    workerTimings: (name) => call<WorkerTimings>("GET", name ? `${w(name)}/timings` : "/workers/timings"),
    work: () => call<Work>("GET", "/work"),
    on: (server) => (server ? createClient({ fetch: raw, csrf, base: serverBase(server) }) : self),
    tryStack: async (project, onStep, signal) => {
      const res = await fetch("/stacks/try", {
        method: "POST",
        headers: { Accept: "text/event-stream", "Content-Type": "application/json", [csrfHeader]: csrf },
        credentials: "same-origin",
        body: JSON.stringify({ project }),
        signal,
      });
      if (!res.ok) throw await refusal(res);
      return readTry(res, onStep);
    },
  };
  return self;
}

// TryEvent is one event of a try's stream: a step, or the try's end.
interface TryEvent {
  step?: TryStep;
  result?: TryResult;
  error?: string;
}

// readTry follows a try's event stream to its end, as it arrives.
export function readTry(res: Response, onStep: (s: TryStep) => void): Promise<TryResult> {
  return readStream(
    res,
    (ev: TryEvent) => {
      if (ev.step) onStep(ev.step);
      else if (ev.error) throw new Error(ev.error);
      return ev.result;
    },
    "the server ended the try before it finished",
  );
}

// SetupEvent is one event of GET /setup/stream: the report so far, or the
// whole report at its end.
interface SetupEvent {
  progress?: SetupReport;
  report?: SetupReport;
  error?: string;
}

// readSetup follows the setup's event stream to its end, as it arrives.
export function readSetup(res: Response, onProgress: (r: SetupReport) => void): Promise<SetupReport> {
  return readStream(
    res,
    (ev: SetupEvent) => {
      if (ev.progress) onProgress(ev.progress);
      else if (ev.error) throw new Error(ev.error);
      return ev.report;
    },
    "the server ended the setup check before it finished",
  );
}

// readStream reads an event stream's data lines as they arrive, giving
// each to take until take returns the stream's result.
async function readStream<E, T>(res: Response, take: (ev: E) => T | undefined, cut: string): Promise<T> {
  const reader = res.body?.getReader();
  const decoder = new TextDecoder();
  let buf = reader ? "" : await res.text();
  for (;;) {
    const lines = buf.split("\n");
    buf = lines.pop() ?? "";
    for (const line of lines) {
      if (!line.startsWith("data: ")) continue;
      const result = take(JSON.parse(line.slice("data: ".length)) as E);
      if (result !== undefined) return result;
    }
    const chunk = reader ? await reader.read() : { done: true as const, value: undefined };
    if (chunk.done) {
      if (buf.startsWith("data: ")) {
        buf += "\n";
        continue;
      }
      throw new Error(cut);
    }
    buf += decoder.decode(chunk.value, { stream: true });
  }
}

export async function refusal(res: Response): Promise<ApiError> {
  try {
    const body = (await res.json()) as { error?: string; field?: string; reason?: string };
    if (body.error) return new ApiError(res.status, body.error, body.field || undefined, body.reason || undefined);
  } catch {
    // Not JSON: the status says enough.
  }
  return new ApiError(res.status, `HTTP ${res.status}`);
}
