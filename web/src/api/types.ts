// The shapes afm's API answers with, as internal/api/types.go writes them.
// Only the fields the screens read are listed.

export interface ServerInfo {
  name: string;
  version: string;
  ui: boolean;
  server?: string; // its name in the operator's servers.toml; left out for an unnamed one
  servers?: ServerLink[]; // the other named servers that are up; left out by older servers
  release?: ReleaseTrial; // how its release has done since it took it; left out when none is recorded
}

// ReleaseTrial is how a server's release has done since it took it: runs that
// finished, and runs that ended stalled or on an afm error.
export interface ReleaseTrial {
  since: string;
  finished: number;
  failed: number;
}

// SetupReport is a server's setup, as GET /setup and afm setup --check
// report it. A to-do is a step afm cannot check; it never counts as missing.
// A row is checking only in a report still being made.
export type SetupState = "done" | "missing" | "fixed" | "todo" | "checking";

export interface SetupItem {
  name: string;
  state: SetupState;
  fix?: string; // the command or instruction that puts it right
}

export interface SetupReport {
  server: string; // empty for the default server
  pack: string; // empty for none
  items: SetupItem[];
}

// ServerLink is another named server the header links to.
export interface ServerLink {
  name: string;
  ui: string;
}

export interface Run {
  id: number;
  epic: string;
  state: string;
  started_by?: string;
  started_at?: string;
  version?: string;
  repo?: string;
  // repos are every repo the run holds, owner/name, repo first; left out
  // by an older server.
  repos?: string[];
  base?: string;
  // The commands the plan adds to the builder's, and why each risky one is.
  builder_allow?: string[];
  builder_risks?: Record<string, string>;
  // The plan usage, 0 to 1, at which no new ticket starts, and the weekly
  // usage that stops the run; left out until the run starts.
  usage_max?: number;
  weekly_cap?: number;
  // ended says why a finished or stopped run ended; continuable says it can
  // be continued: a stopped run, or a finished one an older afm left with
  // planned tickets not done.
  ended?: string;
  continuable?: boolean;
  // cannot_continue says why a stopped run cannot be continued; its tickets
  // are then offered to a new build of its epic.
  cannot_continue?: string;
  // decisions are those still to come to an end for its tickets: open, or
  // answered and not yet applied, oldest first.
  decisions?: PersonDecision[];
  // tracker_wait is a running run waiting on a tracker whose reads fail:
  // the last error, since when, and when it next tries; absent while the
  // tracker answers.
  tracker_wait?: TrackerWait;
}

// TrackerWait is a run riding out a failing tracker; after fifteen minutes
// of failures the run stops, and afm run --continue takes it up.
export interface TrackerWait {
  error: string;
  since: string;
  next_try: string;
  tries: number;
}

// RunSummary is one run as GET /runs lists them, newest first.
export interface RunSummary {
  run: Run;
  // keys are its tickets' keys, in key order; absent when it has none.
  keys?: string[];
  tickets: number;
  merged: number;
}

// TicketLine is one ticket's row of the report. time_to_pr is in
// nanoseconds, as Go writes a duration; zero means no pull request yet.
export interface TicketLine {
  ticket: string;
  title?: string;
  // repo is the repo it is built in, owner/name.
  repo?: string;
  state: string;
  // wait_reason is why a queued ticket waits, in words.
  wait_reason?: string;
  // moved_to is the run a person's resume moved it to, which holds it
  // now, when state is "moved".
  moved_to?: number;
  pr?: number;
  time_to_pr: number;
  review_rounds?: number;
  ci_rounds: number;
  cost_usd: number;
  peak_memory_bytes: number;
}

export interface Usage {
  ticket?: string;
  role?: string;
  turns: number;
  input_tokens: number;
  cache_write_tokens: number;
  cache_read_tokens: number;
  output_tokens: number;
  cost_usd: number;
}

// Report is a run's morning report, the board's source for totals and the
// ticket table, and the Reports page's whole source. What needs a person
// (ready, held, stalled, questions) is left out of older servers' answers.
export interface Report {
  run: Run;
  tickets: Ticket[];
  lines: TicketLine[];
  usage: Usage[];
  total_usage: Usage;
  plan_approved_at?: string;
  last_merged_at?: string;
  states?: Record<string, number>;
  events?: number;
  ready?: ReadyPR[];
  held?: HeldTicket[];
  stalled?: HeldTicket[];
  questions?: Question[];
  plan_start?: PlanReading;
  plan_end?: PlanReading;
  markdown?: string;
  // "waiting for your decision" while the run runs, nothing builds, and a
  // ticket left waits for a person's decision.
  waiting?: string;
  // performance is left out by a server older than the Performance section.
  performance?: Performance;
}

// Performance is how fast a run finished its tickets. Durations are in
// nanoseconds, as Go writes them; from and to are absent when nothing built.
// working, waiting_on_people and neither split the wall clock; the ticket_
// fields are the same steps summed over every ticket.
export interface Performance {
  from?: string;
  to?: string;
  wall_clock: number;
  working: number;
  waiting_on_people: number;
  neither: number;
  ticket_working: number;
  ticket_waiting: number;
  ticket_stalled: number;
  finished: number;
  tickets_per_day: number;
  tickets: TicketPerf[];
  concurrency: Concurrency;
  resources: PerfResources;
  stalls: StallLoss[];
}

// TicketPerf is a ticket's time in each step, keyed build, checks, qa,
// review, ci, approval, merge, held, stalled and queued.
export interface TicketPerf {
  ticket: string;
  total: number;
  steps: Record<string, number>;
  slowest?: string;
  ci_rounds: number;
  cost_usd: number;
}

// Concurrency's idle_ fields are shares, 0 to 1, of the builders' time.
export interface Concurrency {
  builders: number;
  max_agents: number;
  avg_agents: number;
  peak_agents: number;
  idle_plan: number;
  idle_capacity: number;
  idle_no_work: number;
}

export interface PerfResources {
  samples: number;
  cpus: number;
  memory_bytes: number;
  docker_bytes: number;
  peak_cpu_percent: number;
  avg_cpu_percent: number;
  peak_memory_bytes: number;
  avg_memory_bytes: number;
  stacks: { ticket: string; peak_memory_bytes: number }[];
}

export interface StallLoss {
  ticket: string;
  reason: string;
  lost: number;
}

// ReadyPR is a pull request waiting for a person to approve and merge it.
// opened_at is Go's zero time when the opening was never recorded.
export interface ReadyPR {
  ticket: string;
  pr: number;
  ci?: string;
  opened_at: string;
}

// HeldTicket is a ticket held or stalled, why, and where its work is kept.
export interface HeldTicket {
  ticket: string;
  reason: string;
  pr?: number;
  ref?: string;
  kept?: string;
}

// Question is an agent's question nobody has read yet.
export interface Question {
  id: number;
  from: string;
  to: string;
  body: string;
  state: string;
  asked: string;
}

// PlanReading is the plan's usage, 0 to 1, at a moment of the run.
export interface PlanReading {
  at: string;
  current: number;
  weekly: number;
}

// LogLine is one line the server logged about a run.
export interface LogLine {
  id: number;
  run_id: number;
  level: string;
  time: string;
  message: string;
  attrs?: Record<string, string>;
}

// LogPage is a page of GET /runs/{id}/log: next is the after for the
// following page, more whether there is one.
export interface LogPage {
  run_id: number;
  lines: LogLine[];
  next: number;
  more: boolean;
}

// LogQuery is a page of a run's log to ask for: after a line, at a level
// or louder, about one ticket. Empty fields keep every line.
export interface LogQuery {
  after?: number;
  level?: string;
  ticket?: string;
}

// Project is a kept project; options are the run options it fills in, under
// their Go names. version goes up by one with each change kept.
// RepoOptions is one repo a run or project holds: its GitHub repo and
// the operator's clone of it.
export interface RepoOptions {
  GitHubRepo: string;
  Repo: string;
  Base?: string;
  Remote?: string;
  Worktrees?: string;
  // Checks are the repo's own, run in place of the run's; Project the kept
  // project its options came from.
  Checks?: string[];
  Project?: string;
}

export interface Project {
  name: string;
  pack?: string;
  options: Record<string, unknown>;
  // repos are its own repo then its other repos (options.OtherRepos).
  repos?: RepoOptions[];
  version?: number;
  updated_by?: string;
  updated_at?: string;
}

// TryStep is one step of a stack try, as POST /stacks/try streams it when
// it starts and when it ends. took is in nanoseconds, as Go sends a
// duration. A failed step carries the end of its output; the one that
// failed the try also the service logs that matter.
export interface TryStep {
  name: string;
  status: "running" | "passed" | "failed" | "interrupted";
  took?: number;
  output?: string;
  logs?: string;
}

// TryResult is how a stack try went; peak_memory is in bytes, and kept says
// how to reach and remove a stack left up.
export interface TryResult {
  passed: boolean;
  interrupted?: boolean;
  dir: string;
  branch: string;
  project?: string;
  recipe?: string;
  steps: TryStep[];
  failed?: TryStep;
  peak_memory?: number;
  kept?: { reach: string[]; remove: string[] };
}

// NewProject is what POST /projects is sent.
export interface NewProject {
  name: string;
  pack: string;
  options: { Repo: string; GitHubRepo: string; Base: string; Checks: string[]; OtherRepos?: RepoOptions[] };
}

// ProjectEdit names the project fields PUT /projects/{name} changes.
export interface ProjectEdit {
  repo?: string;
  github_repo?: string;
  pack?: string;
  base?: string;
  checks?: string[];
  other_repos?: RepoOptions[];
}

// Settings are the project options a person may change while its runs
// build. Durations are text, such as "1h30m0s"; a pool size or cap of 0
// takes the pack's, and a usage limit of 0 afm's default.
export interface Settings {
  builders: number;
  qa: number;
  reviewers: number;
  max_agents: number;
  max_sandbox: number;
  turn_timeout: string;
  check_timeout: string;
  review_rounds: number;
  poll: string;
  usage_max: number;
  weekly_cap: number;
  // cpu_idle_floor is the floor in force, 0 for none;
  // cpu_idle_floor_default says it is the default.
  cpu_idle_floor: number;
  cpu_idle_floor_off: boolean;
  cpu_idle_floor_default: boolean;
}

export interface SettingChange {
  field: string;
  from: string;
  to: string;
}

// ProjectChange is one kept change of a project: who changed which fields
// from what to what, and when.
export interface ProjectChange {
  id: number;
  project: string;
  by: string;
  changes: SettingChange[];
  at: string;
}

// RunStart is what POST /runs is sent. With ProjectName the project fills
// in every option left out.
export interface RunStart {
  ProjectName: string;
  Project?: string;
  // Tickets are the picked keys to build instead of every ready ticket.
  Tickets?: string[];
  Base?: string;
  Builders?: number;
  AutoApprovePlan?: boolean;
}

// PlanMake is what POST /plans is sent to plan a kept project's picked
// tickets for a person to approve. Project, the tracker project, only
// names the run when tickets are picked, so it may be left out. Run makes
// approving the plan start its run, the project filling in its options.
export interface PlanMake {
  Mode: "make";
  ProjectName: string;
  Project?: string;
  Tickets: string[];
  Run: { ProjectName: string };
}

// PlanResult is the plan POST /plans made, as afm plan prints it.
export interface PlanResult {
  text: string;
}

// ReadyTicket is one ticket a person may pick for a new run.
export interface ReadyTicket {
  key: string;
  title?: string;
  url?: string;
  blocked_by?: string[];
  reason?: string;
}

// ReadyList is GET /projects/{name}/ready: a tracker project's tickets in
// the ready status, those waiting on blockers, and those held.
export interface ReadyList {
  project: string;
  ready: ReadyTicket[];
  blocked: ReadyTicket[];
  held: ReadyTicket[];
}

export interface Ticket {
  key: string;
  // repo is the repo it is built in, owner/name.
  repo?: string;
  state: string;
  wait_reason?: string;
  // pin is the machine a person pinned the ticket to, which builds every
  // turn of it, and pinned_by who; absent when placement chooses.
  pin?: string;
  pinned_by?: string;
  // moved_to is the run that holds the ticket now, when state is "moved",
  // and moved_state its state there, empty until that run records it.
  moved_to?: number;
  moved_state?: string;
  branch?: string;
  pr?: number;
  run_id?: number;
  attempts?: number;
  started_at?: string;
  pr_opened_at?: string;
  updated_at?: string;
  ci?: string;
  ci_rounds?: number;
  ci_reason?: string;
  // ci_waiting says how long the pull request has waited with no check
  // reported on its head; empty unless it waits so.
  ci_waiting?: string;
  // draft_wait says why the pull request is still a draft though its CI
  // passed; empty unless it is a green draft.
  draft_wait?: string;
  ci_actions?: CIAction[];
  // ci_checks are the checks the last CI verdict was made from; an
  // ignored one did not count.
  ci_checks?: CIResult[];
  stall?: string;
  stall_reason?: string;
  // waits_for is what a held ticket still waits for, another ticket or a
  // person; a resume must confirm it.
  waits_for?: string;
  base_merges?: BaseMerge[];
  merge_commit?: string;
  stack?: { memory_bytes: number; health: string };
  message?: Reach;
  // planned is the plan's view of a ticket no run has started building;
  // state is then "planned".
  planned?: PlannedTicket;
}

// PlannedTicket is a planned ticket as its run's plan sees it: criteria
// read from the tracker and where they were found, or why none are shown,
// and its place in the build order (order of of, from 1).
export interface PlannedTicket {
  summary: string;
  criteria: string[];
  criteria_source?: string;
  criteria_reason?: string;
  repo: string;
  project?: string;
  role: string;
  size?: string;
  produces: string[];
  consumes: string[];
  depends_on: string[];
  builds_on: string[];
  waits_for_tickets: string[];
  waits_for_contracts: string[];
  builds_on_base: string[];
  // waits is each thing it waits for in plain words: which ticket, which
  // surface, and whether a contract, a blocker or a conflict set.
  waits?: string[];
  order: number;
  of: number;
  url?: string;
}

// Reach is who a message about a ticket reaches: its builder, the role at
// work now, or why nobody is working on it.
export interface Reach {
  to: string;
  working?: string;
  reason?: string;
}

// CIAction is one rerun or fix round afm gave a ticket's pull request.
export interface CIAction {
  action: "rerun" | "fix_round";
  head: string;
  round?: number;
  // rule names the rule that decided a rerun, attempt which rerun on its
  // head it is, and tests a check's failing tests when the rule used them.
  rule?: string;
  attempt?: number;
  checks: { name: string; why?: string; tests?: string[] }[];
  at: string;
}

// CIResult is one check a CI verdict was made from, with its result.
export interface CIResult {
  name: string;
  result: "passed" | "failed" | "pending";
  ignored?: boolean;
}

export interface BaseMerge {
  merge: number;
  base: string;
  conflicts?: string[];
  files?: string[];
  reviewed: boolean;
  at: string;
}

// TrackerTicket is GET /tickets/{key}/tracker: the ticket as the tracker
// has it now, or the plan's title and why the tracker could not be read.
export interface TrackerTicket {
  key: string;
  title?: string;
  url?: string;
  status?: string;
  after_merge?: string[];
  reason?: string;
}

export interface AgentSession {
  session: string;
  run_id: number;
  ticket: string;
  role: string;
  runtime: string;
  started_at: string;
  ended_at: string;
  turns: number;
  usage: Usage;
}

// OutputItem is one thing a session did: text, a tool call, or a turn's end.
export interface OutputItem {
  id: number;
  kind: "text" | "tool_use" | "turn_end" | "session";
  text?: string;
  tool?: string;
  input?: unknown;
  is_error?: boolean;
  at: string;
}

export interface OutputPage {
  session: string;
  items: OutputItem[];
  next: number;
  more: boolean;
}

// TicketPeak is a ticket's highest and average readings over the samples
// it appeared in.
export interface TicketPeak {
  ticket: string;
  samples?: number;
  peak_cpu_percent?: number;
  avg_cpu_percent?: number;
  peak_memory_bytes: number;
  avg_memory_bytes?: number;
}

export interface RunResources {
  run_id: number;
  samples?: number;
  tickets: TicketPeak[];
}

// Load is CPU and resident memory. cpu_percent is a percent of one CPU,
// so 250 is two and a half CPUs.
export interface Load {
  cpu_percent: number;
  memory_bytes: number;
}

// Machine is the machine's size and what every process on it uses.
// memory_total_bytes is zero when the OS would not say. docker is Docker's
// memory limit and use, absent for a run with no stack or when Docker
// would not say.
export interface Machine extends Load {
  cpus: number;
  memory_total_bytes: number;
  docker?: DockerMemory;
}

// DockerMemory is Docker's memory limit and what its running containers use.
export interface DockerMemory {
  total_bytes: number;
  used_bytes: number;
}

// AgentLoad is one running agent turn's process group.
export interface AgentLoad extends Load {
  agent: string;
  role: string;
  ticket?: string;
  pgid: number;
}

// TicketLoad is one ticket's agents and Compose stack; its own figures are
// the two together.
export interface TicketLoad extends Load {
  ticket: string;
  project?: string;
  agents: Load;
  stack: Load;
  stack_health?: string;
}

export interface Message {
  id: number;
  from: string;
  to: string;
  body: string;
  sent: string;
}

export interface UsageProbe {
  known: boolean;
  weekly: number;
  at: string;
  reason?: string;
}

export interface Status {
  run: Run;
  tickets: Ticket[];
  usage_probe?: UsageProbe;
  text: string;
}

// InboxItem is one thing that needs the person. run_id, ticket and pr say
// where its page is; reason, ref and kept why a ticket is held or stalled
// and where its work is kept. decision is the decision put to the person,
// or the one a held ticket waits for; options are a decision's options.
export interface InboxItem {
  // id names a held or stalled ticket's item, "<run>:<ticket>", for
  // dismissing it; other items have none.
  id?: string;
  // github_limit is the notice that GitHub's API allowance is low; its
  // text says when it resets. ci is a pull request whose CI has not passed
  // or that afm's review left a must-fix on, so no one is asked to approve it.
  // base_red is the notice that a repo's base branch is red, so afm merges
  // nothing into it; subject is the repo and text names the merge.
  // base_cancelled is the notice that a repo's base branch's CI was
  // cancelled with no check failed, so afm merges into it as on a green
  // base; text names the cancelled checks. disk is
  // the run's free disk space on the host and in Docker; low_disk a ticket
  // whose stack or check waits for disk space, reason saying how much is free.
  // lease is a ticket whose builder waits for a lease another ticket holds,
  // text saying "waits for <surface>, held by <ticket>".
  // answer_not_applied is the notice that an answered decision's run
  // ended before it applied the answer; text gives the command that does.
  // criteria_edit is a change to a ticket's acceptance criteria that afm
  // could not write; criteria_edit is its number.
  kind:
    | "decision"
    | "plan"
    | "merge"
    | "review"
    | "ci"
    | "held"
    | "stalled"
    | "question"
    | "message"
    | "github_limit"
    | "base_red"
    | "base_cancelled"
    | "disk"
    | "low_disk"
    | "lease"
    | "answer_not_applied"
    | "criteria_edit"
    | (string & {});
  subject: string;
  text: string;
  run_id?: number;
  ticket?: string;
  pr?: number;
  reason?: string;
  ref?: string;
  kept?: string;
  message?: number;
  decision?: number;
  options?: string[];
  can_ask?: boolean;
  criteria_edit?: number;
  // intake and version are on a followed document's item: the intake its
  // new version was taken in as, and what that version brought.
  intake?: number;
  version?: VersionNews;
  // On a pull request waiting on a person: its link, since when it waits
  // (reason says on what), and whom afm asked to review it and when.
  url?: string;
  since?: string;
  asked?: string[];
  asked_at?: string;
}

// VersionNews is what a new version of a followed document brought: its
// clauses changed, added and removed against from (left out when it was the
// first taken in, all its clauses then added), the delta's proposed edits
// and new tickets, review's open questions, and its review's stage while at
// work or failed.
export interface VersionNews {
  doc: string;
  version: string;
  from?: string;
  changed: number;
  added: number;
  removed: number;
  edits: number;
  tickets: number;
  questions: number;
  stage?: string;
  report?: ClauseReport[];
}

// FollowRequest is POST /intake/follow: a document in a git working copy
// on the server's machine, its epic, the repo review reads, and its name
// in clause ids, from the file name when left out.
export interface FollowRequest {
  path: string;
  epic: string;
  repo: string;
  name?: string;
}

// Followed is a document afm follows, as GET /intake/following lists it:
// the version of it taken in last and its intake, when its repository was
// last read and last tried, why that try failed, and the version it still
// states when its text changed without a new one.
export interface Followed {
  id: number;
  path: string;
  name: string;
  epic: string;
  repo: string;
  by: string;
  created: string;
  latest?: string;
  latest_intake?: number;
  read_at?: string;
  checked_at?: string;
  error?: string;
  unversioned?: string;
}

// PersonDecision is a decision the architect put to a person: the
// question, the tickets it affects and holds, its options (numbered from 1)
// and the recommended one with its reason. Once answered, answer is the
// chosen option, and applied what afm did with it so far, oldest first.
export interface PersonDecision {
  id: number;
  run_id: number;
  asker: string;
  // Who decides it. Every decision goes to the operator's inbox; the
  // tracker gets one only the product owner can decide, one a person asks
  // there, and those of the kinds the pack lists (none by default).
  kind?: "product" | "ticket-request" | "operator";
  question: string;
  // The asker's one-line question, a question ticket's title; needs_title
  // is set while it has none and its question is too long to be one, so
  // asking it in the tracker needs one written.
  title?: string;
  needs_title?: boolean;
  // The requirement it would change, such as "Billing PRD 1.3, clause
  // 4.2", and that only the product owner can decide it.
  requirement?: string;
  only_product_owner?: boolean;
  // Why its question ticket was filed: asked, product-owner, kind or
  // intake.
  in_tracker_because?: "asked" | "product-owner" | "kind" | "intake" | (string & {});
  tickets: string[];
  hold: string[];
  options: string[];
  recommended: number;
  reason: string;
  state: "open" | "answered" | (string & {});
  answer?: number;
  note?: string;
  answered_by?: string;
  answered_at?: string;
  tracker_key?: string;
  tracker_url?: string;
  // An answer given on the tracker ticket that names none of the options,
  // and who gave it: afm does not guess, so a person picks.
  tracker_answer?: string;
  tracker_answer_by?: string;
  filed: string;
  // Left out by servers older than the decision card.
  applied?: AppliedStep[];
  applied_at?: string;
  // On the answer's response only: which run applies it, the run that
  // raised it or, once that ended, how to continue it.
  applies?: string;
  // not_applied says, of an answer whose run ended before applying it and
  // that no running run applies, that it is not applied and the command
  // that applies it.
  not_applied?: string;
  // can_ask is set while the open decision can be asked in the pack's
  // tracker; asked, on the ask's response only, says where it is asked.
  can_ask?: boolean;
  asked?: string;
  // An intake review's question has no run (run_id 0): its intake, the
  // epic in tickets, the clauses it is about and who decides it.
  intake_id?: number;
  clauses?: string[];
  owner?: string;
}

// AppliedStep is one thing afm did to a ticket with an answer. step is
// criteria, sent_back, kept, contract, lease or resumed.
export interface AppliedStep {
  at: string;
  run_id: number;
  ticket: string;
  step: string;
  detail: string;
}

export interface MergeResult {
  ticket: string;
  run_id: number;
  pr: number;
  commit: string;
  url: string;
}

// MergePR is one open afm pull request of an epic as Ready to merge shows
// it (GET /epics/{epic}/merges). ci is its checks on its head (passed,
// failed, running or none); qa and review are afm's verdicts (passed or "N
// must-fix", absent when the gate never ran), with the should-fix findings
// left for the pull request. ready offers the Merge button; waits is what
// it waits on when not, and doing what afm is doing about it. fixes_red says
// its CI passed on its red base's tip, so it may merge while main is red.
// marks_ready says it is a draft whose only wait is being a draft: merging
// it marks it ready for review first, then merges. order is its place in merge order, from 1: build order, with those that
// fix red main first. line is its turn in its repo's merge line where the
// run merges in order ("next in line", or "waits its turn to merge (N
// ahead)"), absent where pull requests merge in any order.
export interface MergePR {
  ticket: string;
  title?: string;
  repo: string;
  run_id: number;
  pr: number;
  url?: string;
  ci: string;
  qa?: string;
  review?: string;
  should_fix: string[];
  mergeable: boolean;
  merge_state?: string;
  ready: boolean;
  waits: string[];
  doing?: string;
  fixes_red?: boolean;
  marks_ready?: boolean;
  order: number;
  line?: string;
}

// EpicMerges is an epic's Ready to merge, in merge order, and how many are
// ready. stopped are the repos afm merges nothing into, but a pull request
// that fixes red main, because their base is red, each "<repo>: <why>", naming the afm merge that turned it red.
// cancelled are the repos whose base's CI was cancelled with no check
// failed, each "<repo>: <why>"; afm merges into them as on a green base.
// repairs are afm's repairs of those red bases, each "<repo>: <base> is red
// since <merge>, fix: <ticket>", until the base is green. stepped_out are
// the tickets of its repos' merge lines that stepped out of them, not in
// prs, in build order.
export interface EpicMerges {
  epic: string;
  prs: MergePR[];
  ready: number;
  stopped: string[];
  cancelled?: string[];
  repairs?: string[];
  stepped_out?: LineStep[];
}

// LineStep is a ticket that stepped out of its repo's merge line because it
// is not moving toward merge (held, stalled, blocked, not built yet, its CI
// failed or it waits on a decision), with why. pr is absent for a ticket
// with no pull request yet.
export interface LineStep {
  ticket: string;
  repo: string;
  pr?: number;
  why: string;
}

// EpicMergeAll is what Merge all ready did: those merged in order, and the
// first that failed with why, and those not tried after it.
export interface EpicMergeAll {
  epic: string;
  merged: MergeResult[];
  failed?: string;
  reason?: string;
  left: string[];
}

// ResumeOptions are POST /tickets/{key}/resume's body: a note for the
// builder, and confirm for a ticket that still waits for something.
export interface ResumeOptions {
  note?: string;
  confirm?: boolean;
}

// ResumeResult is a resume as afm recorded it. rerun is the run afm
// started to build the ticket again on its approved plan; without one,
// replan says why it waits for the next plan.
export interface ResumeResult {
  ticket: string;
  run_id: number;
  by: string;
  note?: string;
  reason?: string;
  waits?: string;
  session?: string;
  status?: string;
  rerun?: number;
  replan?: string;
  // waived says which open review finding the note waived, or that it
  // waived none.
  waived?: string;
  // answered says which open decision holding the ticket the resume
  // answered as applied.
  answered?: string;
}

// DismissOptions are POST /inbox/{id}/dismiss's body: why the person
// dismisses a held or stalled ticket's item.
export interface DismissOptions {
  reason: string;
}

// DismissResult is a dismissal as afm recorded it.
export interface DismissResult {
  id: string;
  run_id: number;
  ticket: string;
  by: string;
  reason: string;
}

// ReworkOptions are POST /tickets/{key}/rework's body: the note that is the
// builder's instruction.
export interface ReworkOptions {
  note: string;
}

// ReworkResult is a send back as afm recorded it: the run that has the pull
// request open takes it at its next poll as round of rounds; a round past
// rounds holds the ticket for a person instead.
export interface ReworkResult {
  ticket: string;
  run_id: number;
  pr: number;
  by: string;
  note: string;
  round: number;
  rounds: number;
}

// planning is a plan the architect is making, and failed one that failed
// before it was recorded; both carry progress, and failed its error.
export type PlanState = "waiting" | "approved" | "rejected" | "superseded" | "closed" | "planning" | "failed";

// PlanProgress is how far the architect has got with a plan: the tickets
// planned of the total, what it is asked now, each ticket planned so far,
// oldest first, and when planning started.
export interface PlanProgress {
  planned: number;
  total: number;
  question?: string;
  started_at: string;
  tickets: PlanningTicket[];
}

// PlanningTicket is the architect's decision on one ticket while planning,
// or, with held, why it was held for a person. repo and repo_why are where
// it is built and why, in a plan of several repos.
export interface PlanningTicket {
  key: string;
  repo?: string;
  repo_why?: string;
  produces: string[];
  consumes: string[];
  size?: string;
  builds_on: string[];
  held?: string;
  at: string;
}

// PlanStep is one thing that happened to a plan: kind is plan_approved,
// plan_rejected or plan_superseded.
export interface PlanStep {
  at: string;
  kind: string;
  text: string;
}

export interface PlanSurface {
  name: string;
  paths: string[];
  contract?: string;
  owner?: string;
  additive?: boolean;
}

export interface PlanTicket {
  key: string;
  title?: string;
  project?: string;
  // repo is the repo it is built in, and repo_why why; empty in older plans.
  repo?: string;
  repo_why?: string;
  role: string;
  size?: string;
  ready: boolean;
  depends_on: string[];
  builds_on: string[];
  produces: string[];
  consumes: string[];
  waits_for_tickets: string[];
  waits_for_contracts: string[];
  builds_on_base: string[];
  // waits is each thing it waits for in plain words, as PlannedTicket's.
  waits?: string[];
}

// DecisionKind is what a decision ruled on.
export type DecisionKind = "lease" | "contract" | "change" | "stall" | "schema" | "plan" | "other";

// PlanDecision is one architect decision, on the plan page and as
// GET /runs/{run}/decisions lists them, newest first.
export interface PlanDecision {
  id: number;
  kind: DecisionKind;
  question: string;
  answer: string;
  reason: string;
  tickets: string[];
  at: string;
}

// PlanView is GET /runs/{run}/plan: the plan as the plan page shows it,
// its tickets in build order.
export interface PlanView {
  run: Run;
  state: PlanState;
  created_at: string;
  approved_by?: string;
  approved_at?: string;
  rejected_by?: string;
  reject_reason?: string;
  superseded?: string;
  timeline?: PlanStep[];
  surfaces: PlanSurface[];
  surfaces_from?: string;
  surface_map?: string;
  tickets: PlanTicket[];
  conflict_sets: { surface: string; tickets: string[] }[];
  // contract_cycles are the loops of tickets that write contracts for each
  // other, each naming the ticket afm starts first; older servers send none.
  contract_cycles?: string[];
  // order_links are the tracker blocks links afm wrote for the order the
  // plan infers, and order_disagrees each order a tracker link runs
  // against, left as it is; older servers send neither.
  order_links?: { link: string; why: string; error?: string }[];
  order_disagrees?: string[];
  held: { ticket: string; reason: string }[];
  // picked and left_out are set for a plan of picked tickets only.
  picked?: string[];
  left_out?: { ticket: string; reason: string }[];
  decisions: PlanDecision[];
  // repos are the run's repos a ticket may move to; empty for one repo.
  repos?: string[];
  // repo_projects name, by owner/name, the kept project each repo's
  // options came from, where the plan recorded one.
  repo_projects?: Record<string, string>;
  // builder_deny are, by owner/name, the commands the pack's recipe for
  // each repo refuses its builders and QA; left out when none refuses any.
  builder_deny?: Record<string, string[]>;
  // progress is how far a plan being made, or one that failed, got before
  // it was recorded; error is why a failed plan failed.
  progress?: PlanProgress;
  error?: string;
  // foundation is the architect's proposal to split a foundation ticket out
  // of a plan chained on shared new design, and what became of it; chain_stands
  // says why a long chain got none. Older servers send neither.
  foundation?: PlanFoundation;
  chain_stands?: string;
}

// PlanFoundation is a proposed foundation ticket: its title, criteria and
// why, the tickets that would build on it and the line each gains, and the
// plan's shape as planned and with the split. decision is "accepted" or
// "declined" once the plan was approved; key is the filed foundation.
export interface PlanFoundation {
  title: string;
  criteria: string[];
  reason: string;
  tickets: string[];
  surfaces: string[];
  builds_on: string;
  planned: { tickets: number; chain: string[]; peak: number; builders?: number };
  with_split: { tickets: number; chain: string[]; peak: number; builders?: number };
  planned_text: string;
  with_split_text: string;
  decision?: "accepted" | "declined";
  key?: string;
}

// PlanWindow is one plan usage window, such as seven_day. used is null
// when the window has reset since the CLI last reported it.
export interface PlanWindow {
  name: string;
  model: string;
  used: number | null;
  resets_at: string;
}

// PlanUsage is plan usage as GET /resources gives it. weekly is the
// server's own /usage read, taken at `at`, for the week that resets at
// resets_at. reading is true when there is no current figure (none yet, or
// last week's) and one is being read; failed is why the latest read failed,
// when weekly is the last good figure. An older server leaves them out.
export interface PlanUsage {
  current: number;
  weekly: number;
  windows: PlanWindow[];
  at?: string;
  resets_at?: string;
  reading?: boolean;
  failed?: string;
}

// Sample is the latest reading of a run's agents and stacks, of the
// machine and of plan usage. An older server may leave out the lists. A
// run with no sample yet, or a server with no run, has plan usage alone
// and no `at`.
export interface Sample {
  run_id: number;
  at?: string;
  machine?: Machine;
  tickets?: TicketLoad[];
  agents?: AgentLoad[];
  plan?: PlanUsage;
}

export interface AfmEvent {
  id: number;
  run_id: number;
  // An intake's own events (GET /intake/{id}/events) have no run.
  intake_id?: number;
  kind: string;
  subject: string;
  body: string;
  at: string;
}

// IntakeRequest is POST /intake: a requirements document for an epic, its
// Markdown text sent by the browser.
export interface IntakeRequest {
  name: string;
  epic: string;
  format: string;
  text: string;
  version?: string;
  // delta_from is the kept version this one is compared with, which must
  // be the document's latest.
  delta_from?: string;
}

// IntakeDoc is one stored requirements document. delta_from is the version
// a delta compared it with, left out for one taken in whole.
export interface IntakeDoc {
  id: number;
  name: string;
  epic: string;
  format: string;
  version: string;
  clauses: number;
  by: string;
  created: string;
  delta_from?: string;
  // stage is set while its agents are at work, or when they failed, with
  // when that stage began. On an epic's page it is also superseded for a
  // version never drafted that a newer one replaced.
  stage?: "reviewing" | "drafting" | "failed" | "superseded";
  started_at?: string;
}

// Clause is one sentence of a requirement, or one table row.
export interface Clause {
  id: string;
  requirement: string;
  sentence: number;
  label?: string;
  text: string;
}

// IntakeStatus is GET /intake/{id}/status: where an intake stands, not
// reviewed (indexed), reviewing, waiting on open questions, ready to
// draft, drafting, drafted with clauses left uncarried, drafted, failed
// with its error, or superseded (never drafted, and a newer version was
// taken in); and review's questions as decisions, open or answered.
// started_at is when the stage its agents are at, or failed at, began.
export interface IntakeStatus {
  id: number;
  name: string;
  version: string;
  epic: string;
  stage: "indexed" | "reviewing" | "waiting" | "ready" | "drafting" | "uncarried" | "drafted" | "failed" | "superseded" | (string & {});
  started_at?: string;
  error?: string;
  open: number;
  questions: PersonDecision[];
  uncarried?: string[];
  // repo is the folder the intake is reviewed and drafted against; while
  // it has none, repos are the stack recipes' repos to pick one from.
  repo?: string;
  repos?: RepoChoice[];
}

// RepoChoice is a repo the pack has a stack recipe for, with the folder a
// kept project has it in, when one does.
export interface RepoChoice {
  recipe: string;
  github: string;
  dir?: string;
}

// LedgerRow is one clause and what carries it: drafts and tickets,
// nothing to build or deferred with a reason, or nothing yet. flags are
// drafts citing the clause whose criterion keeps its subject as it is.
export interface LedgerRow {
  clause: Clause;
  status: "carried" | "nothing" | "deferred" | "uncarried" | (string & {});
  drafts?: string[];
  tickets?: string[];
  reason?: string;
  flags?: LedgerFlag[];
}

// LedgerFlag is a draft's criterion that undoes a clause it cites, and why.
export interface LedgerFlag {
  draft: string;
  criterion: string;
  clause: string;
  why: string;
}

// IntakeLedger is GET /intake/{id}/ledger: every clause in document order,
// and the ids of those still uncarried.
export interface IntakeLedger {
  id: number;
  rows: LedgerRow[];
  uncarried: string[];
  flagged: string[];
}

// Draft is one drafted ticket, as GET /intake/{id}/drafts lists them. Once
// created it has its tracker key; a held one is created, but its read-back
// found a problem.
export interface Draft {
  id: string;
  summary: string;
  kind: string;
  repo: string;
  size: string;
  criteria: string[];
  depends_on: string[];
  clauses: string[];
  state: "draft" | "approved" | "dropped" | "created" | "held";
  ticket?: string;
  url?: string;
  problem?: string;
  // criteria_source is set only for a ticket that existed before afm: its
  // criteria were found under their heading, recovered from a list
  // elsewhere (a person confirms them), or are missing, which holds it.
  criteria_source?: "found" | "recovered" | "missing";
  // description is the rest of the ticket in Markdown, as drafting wrote it
  // or a person edited it; depends_on_reasons says, for any of depends_on,
  // the interface, table or contract it runs through.
  description?: string;
  depends_on_reasons?: Record<string, string>;
}

// DraftEdit is a person's edit to a draft: its title and criteria, and its
// description, which "" clears and leaving out keeps as it was.
export interface DraftEdit {
  title: string;
  criteria: string[];
  description?: string;
}

// CreateResult is what POST /intake/{id}/approve answers: every draft as
// it now is, the keys created, the tickets held for a person and the
// command that plans the epic.
export interface CreateResult {
  epic: string;
  drafts: Draft[];
  created: string[];
  held: Draft[];
  plan: string;
  unassigned?: string[];
}

// IntakeDraftResult is what POST /intake/{id}/draft answers: waiting is
// true while a review question is open, and nothing is drafted then;
// started names the stage it started, which runs on in the background.
export interface IntakeDraftResult {
  id: number;
  waiting: boolean;
  uncarried: string[];
  started?: "reviewing" | "drafting";
}

// Proposal is a change a delta proposes for a person to approve: edit
// rewords a ticket's criterion, ticket asks for a new ticket, remove drops
// a criterion.
export interface Proposal {
  id: number;
  intake: number;
  kind: "edit" | "ticket" | "remove";
  ticket?: string;
  old_clause?: string;
  new_clause?: string;
  old_text?: string;
  new_text?: string;
  state: "proposed" | "approved" | "dismissed" | "superseded";
  // Why one dismissed or superseded was closed unapplied.
  reason?: string;
  decided_by?: string;
  decided?: string;
  // What approving it did to the ticket in the tracker; only the answer to
  // an approval has it.
  tracker?: ProposalTracker;
}

// ProposalTracker is what an approval did to its ticket: rewrote its
// criteria, created a follow-up because its work is started or finished,
// created a ticket for a new clause, only commented, or nothing. problem is a
// failed write or read-back, left for a person.
export interface ProposalTracker {
  action: "updated" | "follow_up" | "created" | "commented" | "none";
  status?: string;
  follow_up?: string;
  created?: string;
  unassigned?: string;
  drop?: string;
  told?: boolean;
  // description, on an update, says whether the rest of the ticket's
  // description was kept as the tracker had it or rewritten by the change.
  description?: "kept" | "rewritten";
  problem?: string;
}

// IntakeDelta is GET /intake/{id}/delta: what a new version changed from
// the version it was compared with, and the changes proposed for it.
export interface IntakeDelta {
  from: string;
  unchanged: number;
  changed: { old: Clause; new: Clause }[];
  added: Clause[];
  removed: Clause[];
  proposals: Proposal[];
  report: ClauseReport[];
}

// ClauseReport is one changed, added (no old) or removed (no new) clause,
// the tickets carrying it and what afm recommends.
export interface ClauseReport {
  old?: Clause;
  new?: Clause;
  tickets: string[];
  recommendation: "no work" | "new ticket";
  why: string;
}

// EpicStage is where an epic stands, one stage at a time (GET /epics).
// Following the PRD is no stage: the page shows it as a badge beside them.
export type EpicStage =
  | "reading"
  | "reviewing"
  | "waiting"
  | "drafting"
  | "drafts ready"
  | "tickets created"
  | "ready to build"
  | "planning"
  | "plan waiting for approval"
  | "plan failed"
  | "building"
  | "built"
  | "failed";

// EpicRow is one epic in the Intake list: its document and latest version,
// where it stands, the questions and the drafts and changes waiting, and
// its tickets created and built. intake is the latest version's, whose events carry
// live progress.
export interface EpicRow {
  epic: string;
  path: string;
  name: string;
  latest?: string;
  intake?: number;
  stage: EpicStage | (string & {});
  started_at?: string;
  error?: string;
  open: number;
  waiting: number;
  created: number;
  built: number;
  // counts_at is when the tracker statuses built rests on were read;
  // counts_refreshing says a read is under way, and counts_error why the
  // last one failed.
  counts_at?: string;
  counts_refreshing?: boolean;
  counts_error?: string;
}

// EpicDraft is a draft with the intake and version it belongs to.
export interface EpicDraft extends Draft {
  intake: number;
  version: string;
}

// EpicChange is a change a new version proposes, with what approving it
// does: edit an open ticket, or a new ticket for one finished or under way
// out of a builder's reach.
export interface EpicChange extends Proposal {
  version: string;
  action: "edit" | "new ticket" | "remove" | (string & {});
}

// Epic is GET /epics/{epic}: the epic's row and everything its page shows.
export interface Epic extends EpicRow {
  // existing says the epic started from tickets that existed before afm,
  // its first PRD version their baseline; uncarried are the latest
  // version's clauses no ticket carries. Both are left out by older servers.
  existing?: boolean;
  uncarried?: string[];
  auto_apply: boolean;
  // read_at is when afm last read the PRD; stopped_at and stop_reason say
  // when and why it stopped following it.
  read_at?: string;
  stopped_at?: string;
  stop_reason?: string;
  // to_build are the created tickets not done that no run of the epic
  // holds; can_build says a build may start now (every draft created,
  // nothing planning or building). build_run is the epic's run planned or
  // building now, else its last, and plan_state where its plan stands;
  // planning says its plan is being made, and
  // build_error why the last plan or start failed. build_options are kept
  // with the first build.
  to_build: string[];
  can_build: boolean;
  build_run?: number;
  build_run_state?: string;
  plan_state?: PlanState;
  planning?: boolean;
  build_error?: string;
  build_options?: EpicBuildOptions;
  // freed_runs are the epic's stopped runs that cannot be continued: they
  // hold none of their tickets, so those not done are in to_build again,
  // and offered_again says why. Older servers leave both out.
  freed_runs?: number[];
  offered_again?: string;
  questions: PersonDecision[];
  drafts: EpicDraft[];
  changes: EpicChange[];
  applied: string[];
  repos: string[];
  versions: IntakeDoc[];
  // needs_me is what the epic waits on a person for, as Home shows it;
  // left out by a server older than Home.
  needs_me?: NeedsMe;
  // github_limit says GitHub's API allowance is low and when it resets,
  // while it is; afm polls slowly until then.
  github_limit?: string;
  // activity is what afm does on it now and what comes next, as Home shows
  // it; left out by an older server.
  activity?: Activity;
}

// NeedItem is one thing an epic waits on a person for (internal/api/home.go).
// count is how many it stands for: one, but the drafts and changes to
// approve are one item. run, ticket, decision and pr say where its page is.
export interface NeedItem {
  kind: "question" | "approve" | "plan" | "merge" | "review" | "held" | "qa" | (string & {});
  text: string;
  count: number;
  run?: number;
  ticket?: string;
  decision?: number;
  pr?: number;
  url?: string;
  // since is when a pull request began waiting on a person, and asked whom
  // afm asked to review it.
  since?: string;
  asked?: string[];
}

// NeedsMe is what an epic waits on a person for, and what could not be
// read. approvals are its pull requests waiting only on a person's
// approval, in merge-line order, which the epic page leads with.
export interface NeedsMe {
  count: number;
  items: NeedItem[];
  problem?: string;
  approvals?: ApprovalWait[];
}

// ApprovalWait is a pull request waiting only on approval on GitHub
// (internal/api/home.go); unblocks is how many of its run's unfinished
// tickets wait for it, directly or through others.
export interface ApprovalWait {
  run: number;
  ticket: string;
  pr: number;
  url: string;
  title?: string;
  since?: string;
  unblocks: number;
}

// HomeEpic is one epic's card on Home. followed says afm follows its PRD;
// active_at is its newest activity; usage is the weekly plan usage (0 to 1)
// its runs used so far, known once a run of it read one. A card builds only
// while a run of it runs; with none going, outcome says what its runs did,
// such as "4 of 4 merged".
export interface HomeEpic extends EpicRow {
  outcome?: string;
  followed: boolean;
  read_at?: string;
  stopped_at?: string;
  stop_reason?: string;
  active_at?: string;
  runs: number[];
  needs_me: NeedsMe;
  usage: number;
  usage_known: boolean;
  // activity is what afm does on it now and what comes next; left out by
  // an older server.
  activity?: Activity;
}

// ActivityLine is one line of an epic's activity (internal/api/activity.go):
// who acts, "afm" (with the agent) or "you", what in plain words, since
// when, and, on the person's turn, where they act: a needs-me item, or kind
// "epic" for the epic's own page.
export interface ActivityLine {
  who: "afm" | "you" | (string & {});
  agent?: string;
  text: string;
  since?: string;
  link?: NeedItem;
}

// FeedStep is one step a run took on a ticket.
export interface FeedStep {
  run: number;
  ticket: string;
  agent: string;
  text: string;
  at: string;
}

// ActivityProblem is an error afm hit for an epic, when, and what afm does
// next: retry_at when it tries again on its own.
export interface ActivityProblem {
  text: string;
  at?: string;
  then: string;
  retry_at?: string;
}

// Activity is what afm does on an epic now and what comes next, the latest
// steps of its run building, newest first, and an error it hit.
export interface Activity {
  now: ActivityLine;
  next: ActivityLine;
  feed: FeedStep[];
  problem?: ActivityProblem;
}

// Home is GET /home: every epic the server knows, newest activity first,
// and the plan's weekly usage now.
export interface Home {
  epics: HomeEpic[];
  week: { weekly: number; at?: string; reading?: boolean; failed?: string };
  // tracker_limit, while the tracker is rate-limited, says until when; afm
  // waits it out and carries on by itself.
  tracker_limit?: string;
  // unplaced are the tickets plans left in the tracker's ready state
  // because no kept project holds the repo each needs.
  unplaced?: UnplacedTicket[];
  // pins are the tickets people pinned to a machine.
  pins?: PinnedTicket[];
}

// PinnedTicket is a ticket a person pinned to machine, which builds every
// turn of it; run is its newest run, and waits why it waits there now.
export interface PinnedTicket {
  ticket: string;
  machine: string;
  by: string;
  at: string;
  run?: number;
  waits?: string;
}

// UnplacedTicket is a ticket a plan left out of every run because no kept
// project holds repo; how says how to add one, after which a plan picks it
// up.
export interface UnplacedTicket {
  ticket: string;
  repo: string;
  epic?: string;
  how: string;
  since: string;
}

// EpicBuildOptions are what an epic's builds run with: a kept project
// holding its repos, or else repos, the kept project each repo takes its
// options from, and the builders and usage limits over the projects'.
// POST /epics/{epic}/build keeps those sent the first time; later builds
// use the kept ones.
export interface EpicBuildOptions {
  project: string;
  repos?: EpicRepo[];
  builders: number;
  usage_max: number;
  weekly_cap: number;
}

// EpicRepo is one repo of an epic, as its drafts name it, and the kept
// project whose folder, base, checks, test command and builder patterns it
// takes. The first is the run's own repo.
export interface EpicRepo {
  repo: string;
  project: string;
}

// defaultEpicBuild is what an epic's first build offers, as the server's
// DefaultEpicBuild.
export const defaultEpicBuild = { builders: 6, usage_max: 0.93, weekly_cap: 0.95 };

// EpicApproval is what POST /epics/{epic}/approve did.
export interface EpicApproval {
  epic: string;
  approved: number;
  created: string[];
  problems: string[];
  // The changes closed instead of applied, each saying why: a new ticket
  // for a clause a ticket already carries.
  skipped?: string[];
}

// EpicDismissal is the changes a person dismissed, by id.
export interface EpicDismissal {
  epic: string;
  dismissed: number[];
}

// The operator feed (docs/contracts/operator-feed.md): every item
// needing the operator from every named server, ordered by what unblocks
// most work, then oldest; what is merging and why; and what afm resolved
// itself. Screens render it as it comes and work nothing out themselves.
export interface Feed {
  items: FeedItem[];
  merging: FeedMerge[];
  resolved: FeedNote[];
  // undo_seconds is how long an undoable action can be undone.
  undo_seconds: number;
}

// FeedItem is one thing waiting on the operator. id names it on its
// server; server is that server's name, "" for an unnamed one. A client
// shows a kind it does not know by its title, why and details.
export interface FeedItem {
  id: string;
  server: string;
  kind:
    | "decision"
    | "answer_not_applied"
    | "criteria_edit"
    | "question"
    | "message"
    | "plan"
    | "merge"
    | "review"
    | "stuck"
    | "circular"
    | "held"
    | "stalled"
    | "tracker"
    | "document"
    | "base_red"
    | "base_cancelled"
    | "github_limit"
    | "disk"
    | "low_disk"
    | "usage_limit"
    | "unplaced"
    | "pinned"
    | "setup"
    | "connection"
    | (string & {});
  ticket?: string;
  epic?: string;
  run?: number;
  pr?: number;
  url?: string;
  decision?: number;
  // machine is the worker machine a machine_join item is about.
  machine?: string;
  title: string;
  why: string;
  // unblocks is how many tickets go on once it is acted on.
  unblocks: number;
  since?: string;
  details: string;
  options: FeedOption[];
  // typed says a typed answer is allowed.
  typed: boolean;
}

// FeedOption is one thing that can be done to an item. text says whether
// it takes typed text; undo false says, before it is taken, that it
// cannot be undone.
export interface FeedOption {
  id: string;
  label: string;
  recommended?: boolean;
  why?: string;
  text: "" | "optional" | "required";
  undo: boolean;
}

// FeedMerge is an open pull request, or a ticket behind a lease, and what
// holds it.
export interface FeedMerge {
  server: string;
  run?: number;
  epic?: string;
  ticket?: string;
  pr?: number;
  url?: string;
  title?: string;
  waits: "ready" | "approval" | "ci" | "order" | (string & {});
  why: string;
  since?: string;
}

// FeedNote is something afm resolves itself instead of raising it.
export interface FeedNote {
  server: string;
  kind: "tracker_limit" | "routed" | "retried" | (string & {});
  ticket?: string;
  text: string;
  at?: string;
}

// FeedActRequest takes option on item, on server ("" the one called).
export interface FeedActRequest {
  server: string;
  item: string;
  option: string;
  text?: string;
  by?: string;
}

// FeedAction is an action as taken, or waiting out its undo window.
export interface FeedAction {
  id: string;
  server: string;
  item: string;
  option: string;
  state: "pending" | "done" | "undone" | "failed";
  undo_until?: string;
  result: string;
}
