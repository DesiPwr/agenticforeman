// The end-to-end suite's afm server: a real afm serve on a throwaway store
// and port, with fake claude and gh first on its PATH and a file tracker
// holding the tickets, as the Go tests set afm up. Nothing it does reaches
// Claude, GitHub or Linear, or the operator's own ~/.afm.
import { execFileSync, spawn } from "node:child_process";
import { chmodSync, copyFileSync, existsSync, mkdirSync, mkdtempSync, openSync, readFileSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import process from "node:process";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath } from "node:url";

// Node's fetch has no module to import it from.
const { fetch } = globalThis;

const here = dirname(fileURLToPath(import.meta.url));
const repoRoot = resolve(here, "../../..");

// The kept project and the GitHub repo its clone's remote names.
export const project = "widgets";

// noLoadCap is the suite's projects' load cap: high enough that the host's
// load average never holds a ticket. The suite runs on shared machines, often
// in Docker beside other work, where the load average reads busy while the
// CPU is free, and a held ticket fails tests that are not about capacity.
const noLoadCap = 100000;
export const githubRepo = "acme/widgets";
export const trackerProject = "Widgets";

// The tickets in the file tracker. DEV-1 and DEV-2 are left for the New run
// flow to plan; the server is seeded with a run of DEV-3 and DEV-4, whose
// mention of a repo the pack does not list makes the architect ask a person
// (an inbox decision), and a plan of DEV-5 left waiting for approval.
// DEV-107 and DEV-108 are the seeded circular wait: afm reads
// DEV-108 when it checks DEV-107's merge order. DEV-109 is the seeded Gizmos
// run's, which the Merge flow merges.
const tickets = {
  "DEV-107": ["Sort the widgets", "The widget list is sorted by name"],
  "DEV-108": ["Add a widget sort key", "Each widget has a sort key"],
  "DEV-109": ["Show a gizmo", "It shows a gizmo's name"],
  "DEV-1": ["Show the widget list", "It lists every widget by name"],
  "DEV-2": ["Show one widget's page", "It shows a widget's name and size"],
  "DEV-3": ["Count the widgets on the home page", "The home page says how many widgets there are"],
  "DEV-4": ["Import widgets with the parser from acme/gadgets at 1234567", "It imports a widget file"],
  "DEV-5": ["Delete a widget", "A deleted widget leaves the list"],
  // The seeded stalled ticket: in the tracker, so resuming it moves it
  // back to the ready status and the server takes it.
  "DEV-103": ["Page the widget list", "The widget list shows twenty a page"],
};

const git = (cwd, env, ...args) => execFileSync("git", args, { cwd, env, stdio: "pipe" });

function freePort() {
  return new Promise((ok, fail) => {
    const s = createServer();
    s.once("error", fail);
    s.listen(0, "127.0.0.1", () => {
      const { port } = s.address();
      s.close(() => ok(port));
    });
  });
}

// The foundation flow's tickets, only on a server started with
// foundation: each designs the same machine record, so their plan chains
// three in a row and the architect proposes a foundation for them.
export const foundationTickets = {
  "DEV-121": ["Worker machine record", "A worker machine is kept with its name"],
  "DEV-122": ["Worker machine protocol", "A worker machine answers a ping"],
  "DEV-123": ["Worker machine placement", "A ticket is placed on a worker machine"],
};

// The tickets of the team server's second project, gadgets, in a tracker
// of its own pack: no project of the main server tracks GAD, so
// + Start work there plans GAD keys on team. GAD-2 is for search across
// servers: only team ever holds it.
const gadgetTickets = {
  "GAD-1": ["List the gadgets", "It lists every gadget by name"],
  "GAD-2": ["Show one gadget's page", "It shows a gadget's name"],
};

// writePack writes the pack and its file tracker's tickets. A failing
// setup step adds one whose check fails, which the operator feed raises;
// inOrder merges in the plans' order, so a circular wait is found. review
// is more of the [review] table, as the switches fixture sets how long afm
// waits before asking reviewers. prefix and keys are its tracker's, DEV's
// by default. builderTools are the [build] tools builders get, whose MCP
// servers Setup's Connections checks.
function writePack(dir, { failingSetup = false, inOrder = false, review = "", prefix = "DEV", keys = tickets, builderTools = [] } = {}) {
  mkdirSync(join(dir, "tickets"), { recursive: true });
  const failing = failingSetup
    ? '\n[[setup]]\nname = "Widget registry"\ninstructions = "Sign in to the widget registry."\ncheck = "false"\n'
    : "";
  // One [review] table, as TOML allows a table only once.
  const reviewLines = [inOrder ? 'merge_order = "in_order"' : "", review].filter((l) => l !== "");
  writeFileSync(
    join(dir, "pack.toml"),
    `[tracker]\nkind = "file"\ndir = "tickets"\nprefix = "${prefix}"\nteam = "${prefix}"\n\n` +
      (reviewLines.length ? `[review]\n${reviewLines.join("\n")}\n\n` : "") +
      (builderTools.length ? `[build]\nbuilder_tools = [${builderTools.map((t) => JSON.stringify(t)).join(", ")}]\n\n` : "") +
      '[[setup]]\nname = "Tickets"\ninstructions = "The e2e suite writes its tickets into tickets/."\n' +
      failing,
  );
  for (const key of Object.keys(keys)) setTicketStatus(dir, key, "Todo", keys);
}

// setTicketStatus writes a ticket of keys into the pack's file tracker
// with status.
function setTicketStatus(packDir, key, status, keys = tickets) {
  const [title, criterion] = keys[key];
  writeFileSync(
    join(packDir, "tickets", `${key}.md`),
    `---\ntitle: ${title}\nstatus: ${status}\nproject: ${trackerProject}\n---\n${title}.\n\n## Acceptance criteria\n\n* ${criterion}\n`,
  );
}

// writeRepo makes the project's clone and its remote, a bare repo whose
// path ends in acme/widgets.git, so afm reads it as that GitHub repo.
// branches are pushed too, at main, as the branches of pull requests a
// fixture says earlier runs left open.
function writeRepo(dir, env, branches = []) {
  const remote = join(dir, "remotes", "acme", "widgets.git");
  const clone = join(dir, "widgets");
  mkdirSync(remote, { recursive: true });
  mkdirSync(clone, { recursive: true });
  git(remote, env, "init", "--bare", "-b", "main");
  git(clone, env, "init", "-b", "main");
  writeFileSync(join(clone, "README.md"), "# widgets\n\nThe e2e suite's repo.\n");
  writeFileSync(join(clone, "Makefile"), "test:\n\ttrue\n");
  git(clone, env, "add", ".");
  git(clone, env, "commit", "-m", "chore: start");
  git(clone, env, "remote", "add", "origin", remote);
  git(clone, env, "push", "-u", "origin", "main");
  for (const b of branches) git(clone, env, "push", "origin", `main:${b}`);
  return clone;
}

// writeFakes puts the fake claude and gh in bin, and any more names, such
// as a joining worker's docker, executable whatever mode the checkout gave
// them.
function writeFakes(bin, more = []) {
  mkdirSync(bin, { recursive: true });
  for (const name of ["claude", "gh", ...more]) {
    copyFileSync(join(here, "..", "fakes", name), join(bin, name));
    chmodSync(join(bin, name), 0o755);
  }
}

// Server is a running afm serve and the throwaway directory it keeps
// everything in.
export class Server {
  constructor({ dir, url, token, proc, log, bin, home, addr, tokenFile, launch }) {
    Object.assign(this, { dir, url, token, proc, log, bin, home, addr, tokenFile, launch });
  }

  // restart stops afm serve and starts it again on the same store, port
  // and pack, as an operator restarting it does, and waits until it
  // answers. A server sweeps what waits on people as it starts.
  async restart() {
    await this.stop();
    this.proc = this.launch();
    await waitUp(this);
  }

  // setTicketStatus moves a ticket in the file tracker, as a person
  // moving it in their tracker does.
  setTicketStatus(key, status) {
    setTicketStatus(join(this.dir, "pack"), key, status);
  }

  // setGitHub changes what the fake gh answers from its next call on, as
  // GitHub changing under afm does (see fakes/gh).
  setGitHub(github) {
    writeFileSync(join(this.dir, "github.json"), JSON.stringify(github));
  }

  // seed leaves the named daily-path scenario in the server's store while
  // it runs (internal/e2eseed's SeedScenario), in repo, the kept project's
  // by default.
  seed(seeder, scenario, repo = githubRepo) {
    execFileSync(seeder, ["-scenario", scenario, "-store", join(this.dir, "afm.db"), "-repo", repo], { stdio: "pipe" });
  }

  // seedMachine keeps an approved worker machine, name=key fingerprint, in
  // the server's store while it runs (internal/e2eseed's SeedMachine),
  // standing in for approving its join request.
  seedMachine(seeder, spec) {
    execFileSync(seeder, ["-machine", spec, "-store", join(this.dir, "afm.db")], { stdio: "pipe" });
  }

  // seedMachineWork puts the joined machine name online, building a
  // ticket, with figures and step times (internal/e2eseed's
  // SeedMachineWork), standing in for building on a worker.
  seedMachineWork(seeder, name) {
    execFileSync(seeder, ["-machine-work", name, "-store", join(this.dir, "afm.db"), "-repo", githubRepo], { stdio: "pipe" });
  }

  // finishMachineWork ends the running work of the machine name, as its
  // builds finishing do.
  finishMachineWork(seeder, name) {
    execFileSync(seeder, ["-machine-finish", name, "-store", join(this.dir, "afm.db")], { stdio: "pipe" });
  }

  // calls are what the server asked the fake gh and claude, oldest first.
  calls() {
    const file = join(this.dir, "calls.jsonl");
    if (!existsSync(file)) return [];
    return readFileSync(file, "utf8")
      .split("\n")
      .filter((l) => l !== "")
      .map((l) => JSON.parse(l));
  }

  // api calls the server's API with its token and returns the parsed
  // answer, or throws with the server's message.
  async api(method, path, body) {
    const res = await fetch(this.url + path, {
      method,
      headers: { Authorization: `Bearer ${this.token}`, "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const text = await res.text();
    if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${text}`);
    return text ? JSON.parse(text) : undefined;
  }

  // signInURL is a one-time link that signs a browser in, as afm ui opens.
  async signInURL() {
    const { url } = await this.api("POST", "/ui/sign-in-links", { by: "e2e" });
    return url;
  }

  // plan plans tickets from the kept project as the New run form does, and
  // returns the run it made. allowDevBuild lets approving it start a run
  // from this build, which is no tagged release. builders, when given, is
  // how many tickets the run builds at once.
  async plan(keys, { allowDevBuild = false, builders } = {}) {
    const before = new Set((await this.api("GET", "/runs")).map((s) => s.run.id));
    const run = { ProjectName: project };
    if (allowDevBuild) run.AllowDevBuild = true;
    if (builders) run.Builders = builders;
    await this.api("POST", "/plans", { Mode: "make", ProjectName: project, Tickets: keys, Run: run });
    const made = (await this.api("GET", "/runs")).find((s) => !before.has(s.run.id));
    if (!made) throw new Error(`planning ${keys.join(", ")} made no run`);
    return made.run;
  }

  logTail(lines = 40) {
    if (!existsSync(this.log)) return "";
    return readFileSync(this.log, "utf8").split("\n").slice(-lines).join("\n");
  }

  async stop() {
    if (this.proc.exitCode !== null) return;
    const exited = new Promise((ok) => this.proc.once("exit", ok));
    this.proc.kill("SIGTERM");
    await Promise.race([exited, sleep(15_000)]);
    if (this.proc.exitCode === null) this.proc.kill("SIGKILL");
  }
}

// writeServers names other servers in home's ~/.afm/servers.toml, as an
// operator with more than one server does, so this one's operator feed
// joins theirs. Each is { name, addr, tokenFile }.
function writeServers(home, servers) {
  if (servers.length === 0) return;
  mkdirSync(join(home, ".afm"), { recursive: true });
  const toml = servers.map((s) => `[servers.${s.name}]\naddr = "${s.addr}"\ntoken_file = "${s.tokenFile}"\n`).join("\n");
  writeFileSync(join(home, ".afm", "servers.toml"), toml);
}

// buildSeeder builds cmd/afm-e2e-seed into dir and returns its path.
export function buildSeeder(dir) {
  const out = join(dir, "afm-e2e-seed");
  execFileSync("go", ["build", "-o", out, "./cmd/afm-e2e-seed"], { cwd: repoRoot, stdio: "pipe" });
  return out;
}

// seedEveryKind runs the seeder against server's store while it runs, so
// its operator feed holds every kind of item (internal/e2eseed).
export function seedEveryKind(seeder, server) {
  execFileSync(seeder, ["-store", join(server.dir, "afm.db"), "-repo", githubRepo], { stdio: "pipe" });
}

// The GitHub the operator feed's fixture sees: the release branch afm
// watches is red, and the API allowance is low (fakes/gh).
export const lowAndRed = {
  rateLimit: { limit: 5000, remaining: 300 },
  answers: {
    [`repos/${githubRepo}/branches/release`]: { name: "release", commit: { sha: "r1" } },
    [`repos/${githubRepo}/commits/r1/check-runs?per_page=100`]: {
      check_runs: [{ id: 1, name: "test", status: "completed", conclusion: "failure" }],
    },
    [`repos/${githubRepo}/commits/r1/status?per_page=100`]: { statuses: [] },
    // staging, whose CI a person cancelled: a base_cancelled item, not red.
    [`repos/${githubRepo}/branches/staging`]: { name: "staging", commit: { sha: "s1" } },
    [`repos/${githubRepo}/commits/s1/check-runs?per_page=100`]: {
      check_runs: [{ id: 2, name: "test", status: "completed", conclusion: "cancelled" }],
    },
    [`repos/${githubRepo}/commits/s1/status?per_page=100`]: { statuses: [] },
  },
};

// seedSwitches leaves the Setup screen's switches fixture in server's store
// (internal/e2eseed's SeedSwitches): pull requests earlier runs left open.
export function seedSwitches(seeder, server) {
  execFileSync(seeder, ["-switches", "-store", join(server.dir, "afm.db"), "-repo", githubRepo], { stdio: "pipe" });
}

// The switches fixture's pull requests, as internal/e2eseed names them:
// rerunOn's and rerunOff's CI failed once on a job afm may re-run, and
// reask's waits on review.
export const switchPRs = { rerunOn: { key: "DEV-1", pr: 7 }, rerunOff: { key: "DEV-2", pr: 8 }, reask: { key: "DEV-5", pr: 9 } };

// switchGitHub is what the fake gh says of the switches fixture's pull
// requests: each open on main, waiting on review; DEV-1's and DEV-2's test
// job failed, and DEV-5's checks passed. Re-running a job and asking for
// reviewers succeed. The fake answers every GraphQL query alike, with the
// review decision.
export function switchGitHub() {
  const repo = `repos/${githubRepo}`;
  const answers = {
    graphql: { data: { repository: { pullRequest: { reviewDecision: "REVIEW_REQUIRED" } } } },
    [repo]: { name: "widgets", full_name: githubRepo, default_branch: "main" },
    [`${repo}/branches/main`]: { name: "main", commit: { sha: "base1" } },
    [`${repo}/commits/base1/check-runs?per_page=100`]: { check_runs: [] },
    [`${repo}/commits/base1/status?per_page=100`]: { statuses: [] },
  };
  const at = "2026-01-01T00:00:00Z";
  for (const { key, pr } of Object.values(switchPRs)) {
    const head = `h${pr}`;
    const job = 9000 + pr;
    const failed = pr !== switchPRs.reask.pr;
    answers[`${repo}/pulls/${pr}`] = {
      number: pr,
      state: "open",
      draft: false,
      html_url: `https://github.com/${githubRepo}/pull/${pr}`,
      title: `feat: ${key}`,
      body: "",
      mergeable_state: "blocked",
      updated_at: at,
      user: { login: "afm-bot" },
      head: { sha: head, ref: `afm/${key.toLowerCase()}` },
      base: { ref: "main" },
    };
    answers[`${repo}/pulls/${pr}/reviews?per_page=100`] = [];
    answers[`${repo}/pulls/${pr}/files?per_page=100&page=1`] = [{ filename: "widgets.go" }];
    answers[`${repo}/pulls/${pr}/requested_reviewers`] = { number: pr };
    answers[`${repo}/compare/base1...${head}?per_page=1`] = { behind_by: 0 };
    answers[`${repo}/commits/${head}/status?per_page=100`] = { statuses: [] };
    answers[`${repo}/commits/${head}/check-runs?per_page=100`] = {
      check_runs: [
        {
          id: job,
          name: "test",
          status: "completed",
          conclusion: failed ? "failure" : "success",
          started_at: at,
          completed_at: at,
          app: { slug: "github-actions" },
          check_suite: { id: 1 },
        },
      ],
    };
    // A test failure naming no changed file: one afm may re-run first.
    answers[`${repo}/actions/jobs/${job}/logs`] = "--- FAIL: TestCount (0.02s)";
    answers[`${repo}/actions/jobs/${job}/rerun`] = {};
  }
  return { answers };
}

// gizmos is the repo of the seeded Gizmos run, whose DEV-109 merges alone
// in its line (internal/e2eseed).
const gizmos = "acme/gizmos";

// drafts is the repo of the seeded Drafts run, whose DEV-110 is a draft
// afm found stuck (internal/e2eseed).
const drafts = "acme/drafts";

// pull is repo's pull request n as GitHub reads it: open and clean, or,
// once merged, closed and merged.
export function pull(n, merged, repo = githubRepo) {
  return {
    number: n,
    state: merged ? "closed" : "open",
    merged,
    ...(merged ? { merge_commit_sha: `m${n}` } : {}),
    draft: false,
    html_url: `https://github.com/${repo}/pull/${n}`,
    title: `feat: DEV-${n}`,
    body: "",
    mergeable_state: merged ? "unknown" : "clean",
    user: { login: "afm" },
    head: { sha: `h${n}`, ref: `afm/dev-${n}` },
    base: { ref: "main" },
  };
}

// greenRepo are the answers for repo itself: squash merges allowed, and
// main, which its pull requests merge into, green.
export function greenRepo(repo) {
  return {
    [`repos/${repo}`]: { name: repo.split("/")[1], full_name: repo, default_branch: "main", allow_squash_merge: true, allow_merge_commit: true, allow_rebase_merge: false },
    [`repos/${repo}/branches/main`]: { name: "main", commit: { sha: "b1" } },
    [`repos/${repo}/commits/b1/check-runs?per_page=100`]: {
      check_runs: [{ id: 3, name: "test", status: "completed", conclusion: "success", app: { slug: "github-actions" }, check_suite: { id: 3 } }],
    },
    [`repos/${repo}/commits/b1/status?per_page=100`]: { state: "success", statuses: [] },
  };
}

// greenPull are the answers for repo's pull request n: approved, its
// checks green, up to date with main, and merging when asked.
export function greenPull(n, repo = githubRepo) {
  const p = `repos/${repo}/pulls/${n}`;
  return {
    [p]: pull(n, false, repo),
    [`${p}/reviews?per_page=100`]: [{ user: { login: "ann" }, state: "APPROVED" }],
    [`repos/${repo}/compare/b1...h${n}?per_page=1`]: { status: "ahead", ahead_by: 1, behind_by: 0 },
    [`${p}/files?per_page=100&page=1`]: [{ filename: "src/widgets.js" }],
    [`${p}/commits?per_page=100`]: [{ sha: `h${n}`, commit: { message: `feat: DEV-${n} show the widgets` } }],
    [`repos/${repo}/commits/h${n}/check-runs?per_page=100`]: {
      check_runs: [{ id: n, name: "test", status: "completed", conclusion: "success", app: { slug: "github-actions" }, check_suite: { id: n } }],
    },
    [`repos/${repo}/commits/h${n}/status?per_page=100`]: { state: "success", statuses: [] },
    [`${p}/merge`]: { sha: `m${n}`, merged: true, message: "Pull Request successfully merged" },
  };
}

// The GitHub the main server sees: the seeded DEV-101's,
// DEV-107's and DEV-109's pull requests are open, green and approved, and
// merge when asked. The Needs you flows merge DEV-109 as a Merge item and
// DEV-107 out of a circular wait; DEV-101 stays open for the Work screen's
// flows.
export const readyToMerge = {
  answers: {
    ...greenRepo(githubRepo),
    ...greenRepo(gizmos),
    // The review decision query is GraphQL; the fake answers by path, and
    // it is the only GraphQL call afm makes here.
    graphql: { data: { repository: { pullRequest: { reviewDecision: "APPROVED" } } } },
    ...greenPull(101),
    ...greenPull(107),
    ...greenPull(109, gizmos),
    // DEV-110's draft: green and still a draft, so afm keeps it stuck.
    ...greenRepo(drafts),
    ...greenPull(110, drafts),
    [`repos/${drafts}/pulls/110`]: { ...pull(110, false, drafts), draft: true, mergeable_state: "draft" },
  },
  // Once merged (fakes/gh), a pull request reads as GitHub's would.
  merged: {
    [`repos/${githubRepo}/pulls/101`]: pull(101, true),
    [`repos/${githubRepo}/pulls/107`]: pull(107, true),
    [`repos/${gizmos}/pulls/109`]: pull(109, true, gizmos),
  },
};

// freeAddr is a loopback address nothing listens on, for a named server
// that is down.
export async function freeAddr() {
  return `127.0.0.1:${await freePort()}`;
}

// start starts afm serve on a free port in a new temporary directory and
// waits until it answers. servers are other servers it knows by name;
// github is what the fake gh answers (see fakes/gh), and failingSetup adds
// a pack setup step whose check fails. inOrder has the pack merge a repo's
// pull requests in their plans' order, as a circular wait needs. gadgets
// keeps a second project, tracking GAD in a pack of its own. review is more
// of the pack's [review] table, and branches are pushed to the remote as
// open pull requests' branches (the switches fixture). builderTools are the
// pack's [build] tools, whose MCP servers Setup checks. workerTimeout,
// with workers, is how long a worker may be silent before the conductor
// takes its work back, such as "3s"; empty keeps afm's default.
export async function start({
  servers = [],
  github,
  failingSetup = false,
  inOrder = false,
  gadgets = false,
  review = "",
  branches = [],
  builderTools = [],
  foundation = false,
  workers = false,
  workerTimeout = "",
} = {}) {
  const bin = resolve(process.env.AFM_E2E_BIN ?? join(repoRoot, "bin", "afm"));
  if (!existsSync(bin)) throw new Error(`no afm binary at ${bin}: run make e2e, which builds it with the UI`);
  const dir = mkdtempSync(join(tmpdir(), "afm-e2e-"));
  const home = join(dir, "home");
  mkdirSync(home);
  writeServers(home, servers);
  // HOME keeps afm, git and the fakes out of the operator's own files.
  const env = {
    ...process.env,
    HOME: home,
    PATH: `${join(dir, "bin")}:${process.env.PATH}`,
    AFM_E2E_CALLS: join(dir, "calls.jsonl"),
    GIT_AUTHOR_NAME: "afm e2e",
    GIT_AUTHOR_EMAIL: "e2e@example.com",
    GIT_COMMITTER_NAME: "afm e2e",
    GIT_COMMITTER_EMAIL: "e2e@example.com",
    GIT_CONFIG_NOSYSTEM: "1",
  };
  if (github) {
    env.AFM_E2E_GH_API = join(dir, "github.json");
    writeFileSync(env.AFM_E2E_GH_API, JSON.stringify(github));
  }
  writeFakes(join(dir, "bin"));
  writePack(join(dir, "pack"), { failingSetup, inOrder, review, builderTools, keys: foundation ? { ...tickets, ...foundationTickets } : tickets });
  const clone = writeRepo(dir, env, branches);
  const port = await freePort();
  const url = `http://127.0.0.1:${port}`;
  const log = join(dir, "afm.log");
  const tokenFile = join(dir, "api.token");
  // With workers, it listens for worker machines too, on loopback.
  const listen = workers ? ["--workers-addr", `127.0.0.1:${await freePort()}`] : [];
  if (workers && workerTimeout) listen.push("--worker-timeout", workerTimeout);
  const launch = () => {
    const out = openSync(log, "a");
    return spawn(
      bin,
      ["serve", "--addr", `127.0.0.1:${port}`, "--store", join(dir, "afm.db"), "--token-file", tokenFile, "--pack", join(dir, "pack"), ...listen],
      { env, stdio: ["ignore", out, out] },
    );
  };
  const server = new Server({ dir, url, token: "", proc: launch(), log, bin, home, addr: `127.0.0.1:${port}`, tokenFile, launch });
  await waitUp(server);
  await server.api("POST", "/projects", {
    name: project,
    pack: "",
    options: { Repo: clone, GitHubRepo: githubRepo, Base: "main", Remote: "origin", Team: "DEV", Checks: ["make test"], LoadCap: noLoadCap },
  });
  if (gadgets) {
    writePack(join(dir, "gadgets-pack"), { prefix: "GAD", keys: gadgetTickets });
    await server.api("POST", "/projects", {
      name: "gadgets",
      pack: join(dir, "gadgets-pack"),
      options: { Repo: clone, GitHubRepo: githubRepo, Base: "main", Remote: "origin", Team: "GAD", Checks: ["make test"], LoadCap: noLoadCap },
    });
  }
  return server;
}

// Worker is a worker afm process started beside a conductor: a
// throwaway directory with its own HOME, fakes, store and pack.
export class Worker {
  constructor({ dir, home, url, conductor, proc, log, tokenFile }) {
    Object.assign(this, { dir, home, url, conductor, proc, log, tokenFile, token: "" });
  }

  running() {
    return this.proc.exitCode === null && this.proc.signalCode === null;
  }

  // api calls the worker's own API with its token.
  api(method, path, body) {
    return Server.prototype.api.call(this, method, path, body);
  }

  logTail(lines = 40) {
    return Server.prototype.logTail.call(this, lines);
  }

  // logText is everything the worker has logged.
  logText() {
    return existsSync(this.log) ? readFileSync(this.log, "utf8") : "";
  }

  async stop() {
    if (this.proc.signalCode !== null) return;
    return Server.prototype.stop.call(this);
  }

  // kill ends the worker at once, as a crash or a pulled cable does: it
  // has no chance to say it is going away, so the conductor hears nothing
  // more from it.
  async kill() {
    if (this.proc.exitCode !== null || this.proc.signalCode !== null) return;
    const exited = new Promise((ok) => this.proc.once("exit", ok));
    this.proc.kill("SIGKILL");
    await exited;
  }
}

// startWorker starts a worker afm process beside conductor (a Server, or
// anything with its url and home) and waits until it answers.
// It has a throwaway directory and HOME of its own, never the
// conductor's, its own fake claude and gh, store and pack, and is told the
// conductor's address in AFM_CONDUCTOR. The worker runs as afm serve; a
// machine joining by link is joinWorker's. args replace the command afm is
// run with, given its port as {port}, its store as {store}, its token
// file as {token} and its pack as {pack}, for the parts that change it.
// ready, when given, is what to wait for instead of its API answering, for
// a command that serves none, such as afm worker connect.
// env adds to the worker's environment.
export async function startWorker(conductor, { args, ready, env: extra } = {}) {
  const bin = resolve(process.env.AFM_E2E_BIN ?? join(repoRoot, "bin", "afm"));
  if (!existsSync(bin)) throw new Error(`no afm binary at ${bin}: run make e2e, which builds it with the UI`);
  const dir = mkdtempSync(join(tmpdir(), "afm-e2e-worker-"));
  const home = join(dir, "home");
  mkdirSync(home);
  if (conductor.home && resolve(conductor.home) === resolve(home)) throw new Error("a worker must not share the conductor's home");
  const env = {
    ...process.env,
    HOME: home,
    PATH: `${join(dir, "bin")}:${process.env.PATH}`,
    AFM_E2E_CALLS: join(dir, "calls.jsonl"),
    AFM_CONDUCTOR: conductor.url,
    GIT_AUTHOR_NAME: "afm e2e worker",
    GIT_AUTHOR_EMAIL: "e2e-worker@example.com",
    GIT_COMMITTER_NAME: "afm e2e worker",
    GIT_COMMITTER_EMAIL: "e2e-worker@example.com",
    GIT_CONFIG_NOSYSTEM: "1",
    ...extra,
  };
  delete env.AFM_E2E_GH_API;
  writeFakes(join(dir, "bin"));
  writePack(join(dir, "pack"));
  const port = await freePort();
  const tokenFile = join(dir, "api.token");
  const fill = { "{port}": String(port), "{store}": join(dir, "afm.db"), "{token}": tokenFile, "{pack}": join(dir, "pack") };
  const command = (args ?? ["serve", "--addr", "127.0.0.1:{port}", "--store", "{store}", "--token-file", "{token}", "--pack", "{pack}"]).map((a) =>
    Object.entries(fill).reduce((s, [k, v]) => s.replaceAll(k, v), a),
  );
  const log = join(dir, "afm.log");
  const out = openSync(log, "a");
  const proc = spawn(bin, command, { env, stdio: ["ignore", out, out] });
  const worker = new Worker({ dir, home, url: `http://127.0.0.1:${port}`, conductor: conductor.url, proc, log, tokenFile });
  try {
    await (ready ? waitFor(worker, ready) : waitUp(worker));
  } catch (err) {
    await worker.stop();
    throw err;
  }
  return worker;
}

// Reporter is the e2e worker's reports to its conductor: the
// test-only seeder's -report, which reports this machine's figures as the
// approved worker machine, with a key of the machine's own, every interval,
// its figures set from the file at figures. afm serve has no test-only way
// to do so.
export class Reporter {
  constructor({ proc, log }) {
    Object.assign(this, { proc, log });
  }

  output() {
    return existsSync(this.log) ? readFileSync(this.log, "utf8") : "";
  }

  async stop() {
    return Server.prototype.stop.call(this);
  }
}

// startReporter starts seeder's -report for machine, which conductor's
// store holds approved, beside worker, and returns it once it runs.
export async function startReporter(seeder, conductor, { machine, figures, every = "1s" }) {
  const dir = mkdtempSync(join(tmpdir(), "afm-e2e-reporter-"));
  const log = join(dir, "reporter.log");
  const out = openSync(log, "a");
  const args = ["-report", machine, "-conductor", conductor.url, "-store", join(conductor.dir, "afm.db"), "-figures", figures, "-every", every];
  const proc = spawn(seeder, args, { stdio: ["ignore", out, out] });
  const reporter = new Reporter({ proc, log });
  await sleep(200);
  if (proc.exitCode !== null) throw new Error(`the e2e worker's reporter exited at once:\n${reporter.output()}`);
  return reporter;
}

// Joiner is an afm worker join process started beside a conductor:
// it checks its machine and the link, asks to join, and waits
// for the operator's answer, then exits.
export class Joiner {
  constructor({ dir, home, proc, log }) {
    Object.assign(this, { dir, home, proc, log });
    this.done = new Promise((ok) => proc.once("exit", (code) => ok(code)));
  }

  running() {
    return Worker.prototype.running.call(this);
  }

  // output is what it has printed so far.
  output() {
    return existsSync(this.log) ? readFileSync(this.log, "utf8") : "";
  }

  // waitFor waits until it has printed text, or throws with what it did
  // print.
  async waitFor(text, ms = 30_000) {
    for (const deadline = Date.now() + ms; ; ) {
      if (this.output().includes(text)) return;
      if (Date.now() > deadline || !this.running()) throw new Error(`afm worker join never printed ${JSON.stringify(text)}:\n${this.output()}`);
      await sleep(100);
    }
  }

  // exited waits for it to exit and gives its code.
  exited(ms = 30_000) {
    return Promise.race([this.done, sleep(ms).then(() => Promise.reject(new Error(`afm worker join did not exit within ${ms} ms:\n${this.output()}`)))]);
  }

  async stop() {
    return Server.prototype.stop.call(this);
  }
}

// joinWorker runs afm worker join with link beside conductor, as a machine's
// owner does, in a throwaway directory with its own HOME and
// fakes: claude logged in, gh logged in as e2e, and Docker running. push
// are the conductor's repos its gh may push to. name is the machine's name.
// slots, when given, is how many it offers, rather than what its checks
// find this machine can take.
export async function joinWorker(conductor, link, { name = "box", push = [], slots } = {}) {
  const bin = resolve(process.env.AFM_E2E_BIN ?? join(repoRoot, "bin", "afm"));
  if (!existsSync(bin)) throw new Error(`no afm binary at ${bin}: run make e2e, which builds it with the UI`);
  const dir = mkdtempSync(join(tmpdir(), "afm-e2e-join-"));
  const home = join(dir, "home");
  mkdirSync(home);
  if (conductor.home && resolve(conductor.home) === resolve(home)) throw new Error("a worker must not share the conductor's home");
  const github = join(dir, "github.json");
  writeFileSync(github, JSON.stringify({ answers: Object.fromEntries(push.map((r) => [`repos/${r}`, { full_name: r, permissions: { push: true } }])) }));
  const env = {
    ...process.env,
    HOME: home,
    PATH: `${join(dir, "bin")}:${process.env.PATH}`,
    AFM_E2E_CALLS: join(dir, "calls.jsonl"),
    AFM_E2E_GH_API: github,
  };
  writeFakes(join(dir, "bin"), ["docker"]);
  const log = join(dir, "join.log");
  const out = openSync(log, "a");
  const offer = slots === undefined ? [] : ["--slots", String(slots)];
  const proc = spawn(bin, ["worker", "join", link, "--name", name, "--home", join(home, ".afm", "worker"), "--poll", "200ms", "--pings", "2", "--wait", "2m", ...offer], {
    env,
    stdio: ["ignore", out, out],
  });
  return new Joiner({ dir, home, proc, log });
}

// startWorkers joins n machines to conductor (started with workers) and
// connects each, as many as a flow needs: each by a new join
// link, offering and approved for slots (the slots its checks recommend
// follow the load of the machine running the suite), then its afm worker
// connect started with the machine's own key, serving the kept project's
// repo from the conductor's remote. Names are prefix-1 to prefix-n. Each
// is { name, joiner, worker }; on any failure every one started is
// stopped.
export async function startWorkers(conductor, n, { prefix = "box", slots = 2, checkInEvery = "500ms", every = "200ms" } = {}) {
  const started = [];
  const remote = join(conductor.dir, "remotes", "acme", "widgets.git");
  try {
    for (let i = 1; i <= n; i++) {
      const name = `${prefix}-${i}`;
      const made = await conductor.api("POST", "/workers/link", { by: "e2e" });
      const joiner = await joinWorker(conductor, made.link, { name, push: [githubRepo], slots });
      started.push({ name, joiner });
      await joiner.waitFor("Waiting for the operator to approve it");
      await conductor.api("POST", `/workers/${name}/approve`, { by: "e2e", slots, repos: [githubRepo] });
      const code = await joiner.exited();
      if (code !== 0) throw new Error(`afm worker join for ${name} exited with ${code}:\n${joiner.output()}`);
      const links = await conductor.api("GET", "/workers/links");
      const args = ["worker", "connect", "--name", name, "--conductor", links.addresses[0] ?? "", "--fingerprint", links.fingerprint,
        "--key", join(joiner.home, ".afm", "link", "worker.key"), "--repo", `${githubRepo}=${remote}`,
        "--every", every, "--check-in-every", checkInEvery];
      started[started.length - 1].worker = await startWorker(conductor, { args, ready: (w) => /fingerprint=SHA256:/.test(w.logText()) });
    }
  } catch (err) {
    for (const s of started) {
      await s.worker?.stop();
      await s.joiner.stop();
    }
    throw err;
  }
  return started;
}

// waitFor waits until ready(worker) holds, while its process runs.
async function waitFor(worker, ready) {
  for (const deadline = Date.now() + 30_000; ; ) {
    if (worker.proc.exitCode !== null) throw new Error(`the worker exited with ${worker.proc.exitCode}:\n${worker.logTail()}`);
    if (Date.now() > deadline) throw new Error(`the worker was not ready within 30s:\n${worker.logTail()}`);
    if (ready(worker)) return;
    await sleep(100);
  }
}

// waitUp waits until server's afm serve answers with the token it wrote.
async function waitUp(server) {
  for (const deadline = Date.now() + 30_000; ; ) {
    if (server.proc.exitCode !== null) throw new Error(`afm serve exited with ${server.proc.exitCode}:\n${server.logTail()}`);
    if (Date.now() > deadline) throw new Error(`afm serve did not answer on ${server.url} within 30s:\n${server.logTail()}`);
    if (existsSync(server.tokenFile)) {
      server.token = readFileSync(server.tokenFile, "utf8").trim();
      if (await answers(server.url, server.token)) return;
    }
    await sleep(200);
  }
}

async function answers(url, token) {
  try {
    const res = await fetch(`${url}/server`, { headers: { Authorization: `Bearer ${token}` } });
    return res.ok;
  } catch {
    return false;
  }
}
