// Starts the suite's afm servers and seeds them. The main server has a
// running run of DEV-3 and DEV-4, with DEV-4 held for a person's decision,
// and a plan of DEV-5 waiting for approval, so every page has something to
// show. It names two other servers in its servers.toml, for the operator
// feed: "team", a second real server seeded the same way plus a
// plan of DEV-5 waiting that may start a run and a run of GAD-2, which
// only it tracks, and "gone", which is down.
// Both real servers are then seeded with what a run reaches only over hours
// (internal/e2eseed), so between them their feeds hold every kind of item.
// The tests read both from the file AFM_E2E_STATE names.
import console from "node:console";
import { mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import process from "node:process";
import { setTimeout as sleep } from "node:timers/promises";
import { buildSeeder, freeAddr, lowAndRed, readyToMerge, seedEveryKind, start } from "./server.mjs";

// until polls read until it returns a value, or throws saying what it
// waited for with the server's log.
async function until(server, what, read, ms = 60_000) {
  for (const deadline = Date.now() + ms; Date.now() < deadline; await sleep(500)) {
    const got = await read();
    if (got) return got;
  }
  throw new Error(`seeding the e2e server: ${what} within ${ms / 1000}s; afm's log ends:\n${server.logTail()}`);
}

// seed starts a run of DEV-3 and DEV-4 on server and waits for the
// architect's question about DEV-4, which holds it for a person.
async function seed(server) {
  const running = await server.plan(["DEV-3", "DEV-4"], { allowDevBuild: true });
  await server.api("POST", `/runs/${running.id}/plan/approve`, { by: "e2e" });
  await until(server, `run ${running.id} running with its tickets`, async () => {
    const report = await server.api("GET", `/runs/${running.id}/report`);
    return report.run.state === "running" && report.lines.length > 0;
  });
  const decision = await until(server, "the architect's question about DEV-4 in the open decisions", async () => {
    const open = await server.api("GET", "/decisions/open");
    return open.find((d) => d.tickets.includes("DEV-4"));
  });
  return { running, decision };
}

export default async function globalSetup() {
  const seeder = buildSeeder(mkdtempSync(join(tmpdir(), "afm-e2e-seed-")));
  // team's GitHub has a red base and a low allowance, and its pack a setup
  // step that fails, so between them the two feeds hold every kind.
  // It also keeps a gadgets project tracking GAD, which the main server
  // does not, so + Start work picks it for GAD keys.
  const team = await start({ github: lowAndRed, failingSetup: true, gadgets: true });
  const started = [team];
  try {
    await seed(team);
    seedEveryKind(seeder, team);
    // GAD-2, which only team tracks, in a run started there before DEV-5 is
    // planned, so DEV-5's plan stays the newest. Work lists a run's tickets
    // once it starts; search then finds GAD-2 across servers.
    const runs = new Set((await team.api("GET", "/runs")).map((s) => s.run.id));
    await team.api("POST", "/plans", { Mode: "make", ProjectName: "gadgets", Tickets: ["GAD-2"], Run: { ProjectName: "gadgets", AllowDevBuild: true } });
    const gadget = (await team.api("GET", "/runs")).find((s) => !runs.has(s.run.id));
    if (!gadget) throw new Error("planning GAD-2 on team made no run");
    await team.api("POST", `/runs/${gadget.run.id}/plan/approve`, { by: "e2e" });
    await until(team, "GAD-2 in team's Work", async () => (await team.api("GET", "/work?local=1")).tickets.some((t) => t.key === "GAD-2"));
    const teamApprove = await team.plan(["DEV-5"], { allowDevBuild: true });
    const server = await start({
      // Its GitHub has DEV-101's and DEV-107's pull requests ready, which
      // Needs you merges; it merges in order, so DEV-107's circular wait
      // shows.
      github: readyToMerge,
      inOrder: true,
      servers: [
        { name: "team", addr: team.addr, tokenFile: team.tokenFile },
        { name: "gone", addr: await freeAddr(), tokenFile: team.tokenFile },
      ],
    });
    started.push(server);
    const { running, decision } = await seed(server);
    seedEveryKind(seeder, server);
    const waiting = await server.plan(["DEV-5"]);
    const state = join(server.dir, "state.json");
    writeFileSync(
      state,
      JSON.stringify({
        url: server.url,
        token: server.token,
        dir: server.dir,
        running: running.id,
        waiting: waiting.id,
        decision: decision.id,
        bin: server.bin,
        home: server.home,
        addr: server.addr,
        tokenFile: server.tokenFile,
        team: { url: team.url, token: team.token, approve: teamApprove.id },
        seeder,
      }),
    );
    process.env.AFM_E2E_STATE = state;
  } catch (err) {
    await Promise.all(started.map((s) => s.stop()));
    throw err;
  }
  return async () => {
    await Promise.all(started.map((s) => s.stop()));
    for (const s of started) console.log(`afm e2e: a server's files are in ${s.dir} (afm.log is its log, calls.jsonl what it asked the fakes)`);
  };
}
