import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { Page } from "@playwright/test";
import { expect, go, test } from "./fixtures";

// The harness is an ES module, which Playwright's CommonJS test loader
// reaches only through a dynamic import.
type Harness = typeof import("./harness/server.mjs");
const harness = (): Promise<Harness> => import("./harness/server.mjs");
// The fixture's pull requests, as internal/e2eseed and switchGitHub name them.
const switchPRs = { rerunOn: { key: "DEV-1", pr: 7 }, rerunOff: { key: "DEV-2", pr: 8 }, reask: { key: "DEV-5", pr: 9 } };

// Each switch of the Setup screen flipped in the UI and seen to
// change what a real afm serve does with pull requests that earlier runs
// left open (internal/e2eseed's SeedSwitches), against the fake GitHub of
// harness/server.mjs's switchGitHub. This server is the flows' own, so
// restarting it, which sweeps what waits on people, leaves the shared one
// alone.

interface Call {
  bin: string;
  args: string[];
}

interface Step {
  kind: string;
  title: string;
}

type SwitchServer = Awaited<ReturnType<Harness["start"]>>;

const rerunLabel = "Re-run a failed check once before asking";
const reaskLabel = "Ask reviewers again on a schedule";

// signIn opens a sign-in link of server s, as afm ui does.
async function signIn(page: Page, s: SwitchServer) {
  await page.goto(await s.signInURL());
  await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible();
}

// flip sets a switch in the Setup screen and sees the server hold it.
async function flip(page: Page, s: SwitchServer, label: string, on: boolean) {
  await go(page, "#/setup?section=switches");
  const sw = page.getByRole("switch", { name: label });
  await expect(sw).toHaveAttribute("aria-checked", String(!on));
  await sw.click();
  await expect(sw).toHaveAttribute("aria-checked", String(on));
  const held = async () => ((await s.api("GET", "/switches")) as { label: string; on: boolean }[]).find((x) => x.label === label)?.on;
  await expect.poll(held).toBe(on);
}

// since are the calls made after the first n.
const since = (s: SwitchServer, n: number): Call[] => (s.calls() as Call[]).slice(n);
const path = (c: Call) => c.args[c.args.length - 1] ?? "";
const gh = (calls: Call[], p: string) => calls.filter((c) => c.bin === "gh" && path(c) === p);

const repo = "repos/acme/widgets";

// runTakingUp plans and approves a run of the ticket whose pull request an
// earlier run left open, with the ticket in review in the tracker, so the
// run takes the pull request up and watches its CI.
async function runTakingUp(s: SwitchServer, key: string): Promise<number> {
  const run = await s.plan([key], { allowDevBuild: true });
  s.setTicketStatus(key, "In Review");
  await s.api("POST", `/runs/${run.id}/plan/approve`, { by: "e2e" });
  return run.id;
}

// timeline is the ticket's steps in run, none while the run has not taken
// the ticket in yet. A run approved a moment ago takes up the earlier pull
// request just after it starts, and expect.poll fails on the first error its
// callback throws rather than polling again, so a 404 then would end the
// wait at once on a slower runner.
async function timeline(s: SwitchServer, key: string, run: number): Promise<string[]> {
  const at = `/tickets/${key}/timeline?run=${run}`;
  try {
    return ((await s.api("GET", at)) as Step[]).map((st) => `${st.kind}: ${st.title}`);
  } catch (err) {
    if (err instanceof Error && err.message.startsWith(`GET ${at}: 404 `)) return [];
    throw err;
  }
}

// stopRun stops run, which may already have ended on its own, as a run
// whose every ticket is held for a person does.
async function stopRun(s: SwitchServer, run: number) {
  await s.api("POST", `/runs/${run}/stop`, { by: "e2e" }).catch((err: Error) => {
    if (!/already stopped/.test(err.message)) throw err;
  });
  await expect.poll(async () => ((await s.api("GET", `/runs/${run}`)) as { run: { state: string } }).run.state, { timeout: 60_000 }).not.toMatch(/running|stopping/);
}

// runLogs are each run's state and the end of its log.
async function runLogs(s: SwitchServer): Promise<string> {
  try {
    const runs = (await s.api("GET", "/runs")) as { run: { id: number; state: string; epic: string } }[];
    const out: string[] = [];
    for (const { run } of runs) {
      const log = (await s.api("GET", `/runs/${run.id}/log`)) as { lines: { level: string; message: string; attrs?: Record<string, string> }[] };
      out.push(`run ${run.id} ${run.epic} ${run.state}`);
      out.push(`  plan: ${JSON.stringify(await s.api("GET", `/runs/${run.id}/plan`).catch((e: Error) => e.message)).slice(0, 800)}`);
      for (const key of Object.values(switchPRs).map((p) => p.key)) {
        const steps = await s.api("GET", `/tickets/${key}/timeline?run=${run.id}`).catch((e: Error) => e.message);
        out.push(`  ${key}: ${JSON.stringify(steps).slice(0, 800)}`);
      }
      for (const l of log.lines.slice(-25)) out.push(`  ${l.level} ${l.message} ${JSON.stringify(l.attrs ?? {})}`);
    }
    return out.join("\n");
  } catch (err) {
    return `could not read the runs: ${err instanceof Error ? err.message : String(err)}`;
  }
}

// explained runs a flow and, when it fails, says what the server logged
// and asked GitHub, which no page shows.
async function explained(s: SwitchServer, flow: () => Promise<void>) {
  try {
    await flow();
  } catch (err) {
    const asked = (s.calls() as Call[]).filter((c) => c.bin === "gh").map((c) => c.args.join(" ").slice(0, 160));
    const why = err instanceof Error ? err.message : String(err);
    throw new Error(`${why}\n\nafm's log ends:\n${s.logTail(60)}\n\nruns:\n${await runLogs(s)}\n\ngh calls:\n${asked.slice(-60).join("\n")}`, {
      cause: err,
    });
  }
}

// Not serial: each flow stands alone on the server, so one failing does not
// skip the other.
test.describe("each switch flipped in Setup changes what afm does", () => {
  let s: SwitchServer;

  test.beforeAll(async () => {
    const { buildSeeder, seedSwitches, start, switchGitHub } = await harness();
    s = await start({ github: switchGitHub(), review: 'wait = "1m"\nreviewers = ["carol"]', branches: ["afm/dev-1", "afm/dev-2"] });
    seedSwitches(buildSeeder(mkdtempSync(join(tmpdir(), "afm-e2e-seed-"))), s);
  });

  test.afterAll(async () => {
    await s?.stop();
  });

  test("with re-runs on a failed check is re-run once; switched off in Setup, the next failure goes straight to a fix round", async ({ page }) => {
    test.setTimeout(240_000);
    const on = switchPRs.rerunOn;
    const off = switchPRs.rerunOff;
    const rerunOf = (pr: number) => `${repo}/actions/jobs/${9000 + pr}/rerun`;
    const switchedOn = async () => {
      const from = s.calls().length;
      const run = await runTakingUp(s, on.key);
      await expect.poll(() => gh(since(s, from), rerunOf(on.pr)).length, { message: `afm re-ran ${on.key}'s failed job`, timeout: 90_000 }).toBe(1);
      await expect.poll(() => timeline(s, on.key, run), { timeout: 30_000 }).toContainEqual(expect.stringMatching(/^ci_rerun: /));
      expect(await timeline(s, on.key, run)).not.toContainEqual(expect.stringMatching(/^ci_fix: /));
      await stopRun(s, run);
    };
    const switchedOff = async () => {
      await signIn(page, s);
      await flip(page, s, rerunLabel, false);
      const from = s.calls().length;
      const run = await runTakingUp(s, off.key);
      await expect
        .poll(() => timeline(s, off.key, run), { message: `${off.key}'s failure went to a fix round`, timeout: 90_000 })
        .toContainEqual("ci_fix: Fix round 1");
      expect(gh(since(s, from), rerunOf(off.pr)), "afm re-ran a job with re-runs switched off").toEqual([]);
      expect(await timeline(s, off.key, run)).not.toContainEqual(expect.stringMatching(/^ci_rerun: /));
      await stopRun(s, run);
    };
    await explained(s, async () => {
      await switchedOn();
      await switchedOff();
    });
  });

  test("with asking again off reviewers asked long ago are not asked again; switched on in Setup, they are", async ({ page }) => {
    test.setTimeout(240_000);
    const { pr } = switchPRs.reask;
    const asked = `${repo}/pulls/${pr}/requested_reviewers`;
    // The sweep has read the pull request through to its checks.
    const swept = (from: number) => gh(since(s, from), `${repo}/commits/h${pr}/check-runs?per_page=100`).length > 0;
    const switchedOff = async () => {
      const from = s.calls().length;
      await s.restart();
      await expect.poll(() => swept(from), { message: "the sweep read the pull request", timeout: 60_000 }).toBe(true);
      // The ask follows the read within the same sweep; give it time to.
      await page.waitForTimeout(3_000);
      expect(gh(since(s, from), asked), "reviewers were asked again with the switch off").toEqual([]);
    };
    const switchedOn = async () => {
      await signIn(page, s);
      await flip(page, s, reaskLabel, true);
      // Off the page first, so its reads do not fail while the server restarts.
      await page.goto("about:blank");
      const from = s.calls().length;
      await s.restart();
      await expect.poll(() => gh(since(s, from), asked).length, { message: "reviewers asked again", timeout: 60_000 }).toBe(1);
      expect(gh(since(s, from), asked)[0]?.args).toContain("reviewers[]=carol");
    };
    await explained(s, async () => {
      await switchedOff();
      await switchedOn();
    });
  });
});
