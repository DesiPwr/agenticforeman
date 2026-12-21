import { describe, expect, it } from "vitest";
import { builderOutput, events, run, sessions, ticket } from "./fixture";
import { ciChecks, ciRounds, costByRole, facts, filesChanged, findings, ticketEvents, timeline } from "./model";

const mine = ticketEvents(events, "DEV-12");

describe("ticketEvents", () => {
  it("keeps the ticket's own events, by subject or by the ticket in the body", () => {
    expect(mine.some((e) => e.kind === "lease_granted" && e.subject === "billing.invoices")).toBe(true);
    expect(mine.some((e) => e.subject === "billing.ledger" || e.subject === "builder-DEV-13")).toBe(false);
    expect(mine.find((e) => e.kind === "agent_session")?.subject).toBe("builder-DEV-12");
  });
});

describe("timeline", () => {
  const steps = timeline({ run, ticket, events: mine });
  const titles = steps.map((s) => s.title);

  it("has every step from planning to merge, oldest first", () => {
    expect(titles).toEqual([
      "Run 4 started",
      "Lease on billing.invoices",
      "Build started",
      "Contract change asked",
      "Contract change accepted",
      "Builder reported done",
      "QA found 1 to fix",
      "QA passed",
      "Review passed",
      "Pull request #214 opened",
      "CI failed",
      "Rerun",
      "CI failed",
      "Fix round 1",
      "Approved",
      "Base merged",
      "CI failed",
      "Fix round 2",
      "CI passed",
      "Merged",
    ]);
    const times = steps.map((s) => Date.parse(s.at));
    expect([...times].sort((a, b) => a - b)).toEqual(times);
  });

  it("says in a sentence what happened at each step", () => {
    const say = (t: string) => steps.find((s) => s.title === t)?.detail;
    expect(say("Lease on billing.invoices")).toBe("Granted by the plan.");
    expect(say("Contract change asked")).toBe("billing.api: add a currency to Refund, because a refund needs it.");
    expect(say("Contract change accepted")).toBe("billing.api moves to version 2: additive.");
    expect(say("Builder reported done")).toBe("A refund keeps its original tax line.");
    expect(say("QA found 1 to fix")).toBe("Round 0: criterion 2: a refund in another currency gets the wrong rate. Back to the builder.");
    expect(say("Review passed")).toBe("Round 1: nothing must be fixed; 1 left for the pull request.");
    expect(say("Pull request #214 opened")).toBe("12 min after the build started.");
    expect(say("Rerun")).toBe("Requirements review on a17e3c2 rerun once: its log names no changed file.");
    expect(say("Fix round 1")).toBe("The builder fixes Requirements review on a17e3c2: a review check failed again.");
    expect(say("Base merged")).toBe("Merge 1 brought in 9e8d7c6, changing docs/billing.md; reviewed.");
    expect(say("Merged")).toBe("merged #214 (squash) as 4f2c9e1");
  });

  it("says when afm noticed a held ticket merged outside it", () => {
    const noticed = {
      id: 99,
      run_id: 4,
      kind: "merge_noticed",
      subject: "DEV-12",
      at: "2026-11-29T10:00:00Z",
      body: JSON.stringify({ pr: 114, url: "https://github.com/o/r/pull/114", commit: "d8028c1", by: "ann", was: "held" }),
    };
    const [step] = timeline({ ticket: { ...ticket, pr: 0 }, events: [noticed] });
    expect(step).toMatchObject({
      title: "Merged outside afm",
      detail: "Pull request #114 merged by ann as d8028c1 while the ticket was held; afm marked it done.",
      tone: "ok",
    });
  });

  it("shows the pack's review gate marker on a review round", () => {
    const at = "2026-11-29T09:00:00Z";
    const round = (b: object) => ({ id: 1, run_id: 4, kind: "review_findings", subject: "DEV-12", body: JSON.stringify(b), at });
    const [blocked] = timeline({
      ticket: { ...ticket, pr: 0 },
      events: [round({ round: 0, marker: "BRANCH-REVIEW: BLOCKING", findings: [{ severity: "must-fix", summary: "a nil map" }] })],
    });
    expect(blocked?.detail).toBe("Round 0: a nil map. Back to the builder. The review gate said BRANCH-REVIEW: BLOCKING.");
    const [ok] = timeline({ ticket: { ...ticket, pr: 0 }, events: [round({ round: 1, marker: "BRANCH-REVIEW: OK", findings: [] })] });
    expect(ok?.detail).toBe("Round 1: nothing must be fixed. The review gate said BRANCH-REVIEW: OK.");
  });

  it("shows a review the gate could not run as incomplete, never passed", () => {
    const at = "2026-11-29T09:00:00Z";
    const round = (b: object) => ({ id: 1, run_id: 4, kind: "review_findings", subject: "DEV-12", body: JSON.stringify(b), at });
    const [held] = timeline({
      ticket: { ...ticket, pr: 0 },
      events: [round({ round: 0, marker: "BRANCH-REVIEW: OK", incomplete: "tests were not run", findings: [] })],
    });
    expect(held).toMatchObject({
      title: "Review incomplete",
      detail: "Round 0: the review gate could not run: tests were not run. Held for the operator. The review gate said BRANCH-REVIEW: OK.",
      tone: "warn",
    });
  });

  it("shows what the gate left out under the pack's gate_may_skip", () => {
    const at = "2026-11-29T09:00:00Z";
    const round = (b: object) => ({ id: 1, run_id: 4, kind: "review_findings", subject: "DEV-12", body: JSON.stringify(b), at });
    const skipped = "tickets.py; the round-memory write";
    const [passed] = timeline({ ticket: { ...ticket, pr: 0 }, events: [round({ round: 1, marker: "BRANCH-REVIEW: OK", skipped, findings: [] })] });
    expect(passed).toMatchObject({
      title: "Review passed",
      detail: "Round 1: nothing must be fixed. Not run, as the pack allows: tickets.py; the round-memory write. The review gate said BRANCH-REVIEW: OK.",
      tone: "ok",
    });
    const [held] = timeline({
      ticket: { ...ticket, pr: 0 },
      events: [round({ round: 1, marker: "BRANCH-REVIEW: OK", incomplete: "go test", skipped, findings: [] })],
    });
    expect(held?.detail).toBe(
      "Round 1: the review gate could not run: go test. Held for the operator. Not run, as the pack allows: tickets.py; the round-memory write. The review gate said BRANCH-REVIEW: OK.",
    );
  });

  it("shows a resume, who sent it and the note", () => {
    const at = "2026-11-29T09:00:00Z";
    const resumed = timeline({
      ticket: { key: "DEV-12", state: "resumed" },
      events: [
        { id: 1, run_id: 4, kind: "resume_asked", subject: "DEV-12", body: '{"by":"ana","note":"the key is in the vault","reason":"CI failed"}', at },
        { id: 2, run_id: 5, kind: "resumed", subject: "DEV-12", body: '{"by":"ana","note":"the key is in the vault","session":"s-1","from_run":4}', at },
        { id: 3, run_id: 5, kind: "resumed", subject: "DEV-12", body: '{"by":"ana","from_run":4}', at },
      ],
    });
    expect(resumed.map((s) => [s.title, s.detail])).toEqual([
      ["Resumed by ana", "Note for the builder: the key is in the vault. Held because CI failed."],
      ["Builder resumed", "Its session goes on with ana's note: the key is in the vault."],
      ["A new builder starts", "From the kept work of run 4, with ana's resume. No note."],
    ]);
  });

  it("follows a check afm runs for the builder, showing its latest output until it ends", () => {
    const at = "2026-12-03T09:00:00Z";
    const ev = (id: number, kind: string, b: object) => ({ id, run_id: 4, kind, subject: "DEV-12", body: JSON.stringify(b), at });
    const started = ev(1, "check_started", { request: 7, name: "make test", command: "make test", timeout: 1800e9 });
    const out1 = ev(2, "check_output", { request: 7, name: "make test", output: "collecting\n12% done" });
    const out2 = ev(3, "check_output", { request: 7, name: "make test", output: "69% done" });
    const running = timeline({ ticket: { key: "DEV-12", state: "building" }, events: [started, out1, out2] });
    expect(running.map((s) => [s.title, s.detail])).toEqual([["Running make test", "For the builder, outside its session. Latest output: 69% done"]]);

    const finished = ev(4, "check_finished", { request: 7, name: "make test", by: "builder", passed: true, output: "ok\n100% PASS", took: 1500e9 });
    const done = timeline({ ticket: { key: "DEV-12", state: "building" }, events: [started, out1, out2, finished] });
    expect(done.map((s) => [s.title, s.detail, s.tone])).toEqual([
      ["Running make test", "For the builder, outside its session. Latest output: 69% done", "build"],
      ["make test passed", "After 25 min: 100% PASS", "ok"],
    ]);
  });

  it("shows a check the gate reused, who ran it and the stack it last ran on", () => {
    const at = "2026-12-15T23:51:29Z";
    const ev = (id: number, b: object) => ({ id, run_id: 35, kind: "check_reused", subject: "XY-4817", body: JSON.stringify(b), at });
    const got = timeline({
      ticket: { key: "XY-4817", state: "building" },
      events: [
        ev(1, { name: "in-stack: afm-dp-targeted", ran: "gate", head: "6b4463c8aa", stack: "afm35-xy-4817, up at 2026-12-15T23:30:00Z (event 812)", by: "gate" }),
        ev(2, { name: "make lint", request: 4, ran: "builder", head: "6b4463c8aa", by: "gate" }),
      ],
    });
    expect(got.map((s) => [s.title, s.detail, s.tone])).toEqual([
      [
        "Reused in-stack: afm-dp-targeted",
        "Passed when the gate ran it on 6b4463c in stack afm35-xy-4817, up at 2026-12-15T23:30:00Z (event 812); not run again.",
        "ok",
      ],
      ["Reused make lint", "Passed when the builder ran it on 6b4463c; not run again.", "ok"],
    ]);
  });

  it("says when afm ran the checks for a builder that could not see one finish", () => {
    const [step] = timeline({
      ticket: { key: "DEV-12", state: "building" },
      events: [{ id: 1, run_id: 4, kind: "check_unfinished", subject: "DEV-12", body: '{"summary":"make test was killed at 69%"}', at: "2026-12-03T09:00:00Z" }],
    });
    expect(step).toMatchObject({
      title: "afm runs the checks",
      detail: "The builder reported blocked only because a check did not finish in its session: make test was killed at 69%",
      tone: "retry",
    });
  });

  it("shows a builder's questions to the architect and how each was settled", () => {
    const q = (id: number, kind: string, body: object) => ({ id, run_id: 4, kind, subject: "DEV-12", body: JSON.stringify(body), at: `2026-12-03T09:0${id}:00Z` });
    const got = timeline({
      ticket: { key: "DEV-12", state: "building" },
      events: [
        q(1, "builder_question", { ticket: "DEV-12", message: 21, kind: "blocking", question: "Which table holds invoices?" }),
        q(2, "question_answered", { ticket: "DEV-12", message: 21, answer: "The invoices table." }),
        q(3, "question_passed", { ticket: "DEV-12", message: 24, answer: "passed to the person as decision 3: a scope call", decision_id: 3 }),
        q(4, "question_raised", { ticket: "DEV-12", message: 25, answer: "had no answer from the architect in 5m0s" }),
      ],
    });
    expect(got.map((s) => [s.title, s.detail, s.tone])).toEqual([
      ["Asked the architect", "Which table holds invoices?", "build"],
      ["The architect answered", "The invoices table.", "ok"],
      ["Passed to a person", "passed to the person as decision 3: a scope call", "retry"],
      ["Raised to a person", "The question had no answer from the architect in 5m0s, so afm raised it to the person.", "warn"],
    ]);
  });

  it("shows a question the operator answered, naming the answer", () => {
    const got = timeline({
      ticket: { key: "DEV-12", state: "building" },
      events: [{ id: 1, run_id: 4, kind: "operator_answered", subject: "DEV-12", at: "2026-12-03T09:00:00Z",
        body: JSON.stringify({ ticket: "DEV-12", agent: "builder-DEV-12", question_id: 39, question: "Where is the feature map?", message_id: 40, answer: "In docs/map.md." }) }],
    });
    expect(got.map((s) => [s.title, s.detail, s.tone])).toEqual([
      ["Question 39 answered", "builder-DEV-12 asked: Where is the feature map? Answered in message 40: In docs/map.md.", "ok"],
    ]);
  });

  it("says how long a pull request with no check yet has waited, then why afm stopped waiting", () => {
    const ev = (id: number, kind: string, b: object) => ({ id, run_id: 4, kind, subject: "DEV-12", at: `2026-12-03T02:${30 + id}:00Z`, body: JSON.stringify(b) });
    const pending = ev(1, "ci_pending", { pr: 8, head: "h1", no_checks: true });
    const waiting = { ...ticket, pr: 0, ci_waiting: "waiting for CI: no checks reported yet (4 min)" };
    expect(timeline({ ticket: waiting, events: [pending, ev(2, "ci_pending", { pr: 8, head: "h1", checks: ["test"] })] })).toEqual([
      { at: pending.at, title: "Waiting for CI", detail: "waiting for CI: no checks reported yet (4 min)", tone: "retry" },
    ]);
    const none = ev(3, "ci_none", { pr: 8, head: "h1", reason: "no check was reported on h1 in 10 min, so the repo reports no checks" });
    const steps = timeline({ ticket: { ...ticket, pr: 0 }, events: [pending, none] });
    expect(steps.map((s) => [s.title, s.detail, s.tone])).toEqual([
      ["Waiting for CI", "waiting for CI: no checks reported yet on h1.", "retry"],
      ["No CI", "no check was reported on h1 in 10 min, so the repo reports no checks. Held: the pack or project does not allow a repo without CI.", "warn"],
    ]);
    const allowed = ev(3, "ci_none", { pr: 8, head: "h1", reason: "no checks", allowed: true });
    expect(timeline({ ticket: { ...ticket, pr: 0 }, events: [allowed] })[0]).toMatchObject({
      detail: "no checks. CI counts as passed: the pack or project allows a repo without CI.",
      tone: "ok",
    });
  });

  it("gives each step a tone for its dot", () => {
    const tone = (t: string) => steps.find((s) => s.title === t)?.tone;
    expect(tone("CI passed")).toBe("ok");
    expect(tone("CI failed")).toBe("warn");
    expect(tone("Fix round 1")).toBe("build");
    expect(tone("Rerun")).toBe("retry");
  });
});

describe("ciRounds", () => {
  it("has each round's head, failed checks and what afm did", () => {
    expect(ciRounds(ticket, mine)).toEqual([
      { round: "0", head: "a17e3c2", checks: "Requirements review", action: "Rerun once: its log names no changed file", at: ticket.ci_actions?.[0]?.at },
      { round: "1", head: "a17e3c2", checks: "Requirements review", action: "Fix round: a review check failed again", at: ticket.ci_actions?.[1]?.at },
      { round: "2", head: "c4b92f0", checks: "Integration Tests", action: "Fix round: failed after a rerun", at: ticket.ci_actions?.[2]?.at },
      { round: "Done", head: "e05d71b", checks: "None", action: "Every check passed", at: mine.find((e) => e.kind === "ci_passed")?.at },
    ]);
  });

  it("is empty before CI has run", () => {
    expect(ciRounds({ key: "DEV-1", state: "building" }, [])).toEqual([]);
  });
});

describe("ciChecks", () => {
  it("lists every check the last verdict was made from, ignored ones saying so", () => {
    expect(ciChecks(ticket)).toEqual([
      { name: "Integration Tests", result: "Passed", counted: "Counted" },
      { name: "Swagger specs match annotations", result: "Passed", counted: "Counted" },
      { name: "Vercel", result: "Failed", counted: "Ignored by the pack or project" },
    ]);
  });

  it("is empty before afm listed any", () => {
    expect(ciChecks({ key: "DEV-1", state: "building" })).toEqual([]);
  });
});

describe("findings", () => {
  it("lists QA, review and CI findings, blocking first, with whether each was fixed", () => {
    expect(findings(mine)).toEqual([
      { source: "QA, round 0", severity: "Blocking", where: "refund.go:40", text: "criterion 2: a refund in another currency gets the wrong rate", status: "Fixed in round 1" },
      { source: "CI, fix round 1", severity: "Blocking", where: "a17e3c2", text: "Requirements review failed: a review check failed again", status: "Fixed" },
      { source: "CI, fix round 2", severity: "Blocking", where: "c4b92f0", text: "Integration Tests failed: failed after a rerun", status: "Fixed" },
      { source: "Review, round 1", severity: "Should fix", where: "refund_test.go:12", text: "name the currency case's test after the rule", status: "Not blocking" },
    ]);
  });

  it("says a blocking finding no later round cleared is open", () => {
    const open = ticketEvents(events, "DEV-12").filter((e) => e.kind === "qa_findings" && e.body.includes('"round":0'));
    expect(findings(open)[0]?.status).toBe("Open");
    const f = { severity: "must-fix", file: "a.go", line: 1, summary: "nil map write" };
    const again = [0, 1].map((round) => ({ id: round + 1, run_id: 4, kind: "review_findings", subject: "DEV-12", body: JSON.stringify({ round, findings: [f] }), at: "2026-11-27T22:00:00Z" }));
    expect(findings(again).map((r) => r.status)).toEqual(["Open", "Open"]);
    const red = mine.filter((e) => e.kind !== "ci_passed");
    expect(findings(red).find((f) => f.source === "CI, fix round 2")?.status).toBe("Open");
  });
});

// gateRuns are two runs of the review gate, as after a CI fix round: each
// counts its rounds from 0 again.
function gateRuns(): ReturnType<typeof ticketEvents> {
  const x = { severity: "must-fix", file: "a.go", line: 1, summary: "nil map write" };
  const y = { severity: "must-fix", file: "b.go", line: 2, summary: "leaks a goroutine" };
  const rounds: [string, number, unknown[]][] = [
    ["2026-11-27T22:40:00Z", 0, [x]],
    ["2026-11-27T22:40:00Z", 1, []],
    ["2026-11-27T23:10:00Z", 0, [x, y]],
  ];
  return rounds.map(([started, round, fs], i) => ({
    id: i + 1, run_id: 4, kind: "review_findings", subject: "DEV-12", body: JSON.stringify({ started, round, findings: fs }), at: `2026-11-27T23:0${i}:00Z`,
  }));
}

describe("gate runs", () => {
  it("never counts a later run's finding as fixed by an earlier run's round", () => {
    expect(findings(gateRuns()).map((f) => [f.source, f.text, f.status])).toEqual([
      ["Review, gate run 1, round 0", "nil map write", "Fixed in round 1"],
      ["Review, gate run 2, round 0", "nil map write", "Open"],
      ["Review, gate run 2, round 0", "leaks a goroutine", "Open"],
    ]);
  });

  it("adds up the fix rounds of every gate run", () => {
    const later = { id: 9, run_id: 4, kind: "review_findings", subject: "DEV-12", at: "2026-11-27T23:20:00Z",
      body: JSON.stringify({ started: "2026-11-27T23:10:00Z", round: 1, findings: [] }) };
    const value = (evs: typeof mine) => facts({ run, ticket, events: evs }).find((f) => f.label === "Review fix rounds")?.value;
    expect(value(gateRuns())).toBe("1");
    expect(value([...gateRuns(), later])).toBe("2");
  });
});

describe("side panel", () => {
  it("adds up cost by role, highest first", () => {
    expect(costByRole(sessions)).toEqual({
      total: 25.41,
      roles: [
        { role: "builder", cost: 17.5 },
        { role: "reviewer", cost: 4.72 },
        { role: "qa", cost: 3.19 },
      ],
    });
  });

  it("counts the files the builder edited, once each", () => {
    expect(filesChanged(builderOutput)).toEqual(["internal/billing/refund.go", "internal/billing/refund_test.go"]);
  });

  it("has time to PR, plan to merge, fix rounds, reruns, peak memory and files changed", () => {
    expect(facts({ run, ticket, events: mine, peakMemory: 1.6 * 2 ** 30, files: 2 })).toEqual([
      { label: "Time to PR", value: "12 min" },
      { label: "Plan to merge", value: "1h 48m" },
      { label: "CI fix rounds", value: "2" },
      { label: "Review fix rounds", value: "1" },
      { label: "Reruns", value: "1" },
      { label: "Peak memory", value: "1.6 GB" },
      { label: "Files changed", value: "2" },
    ]);
  });

  it("names the machine a person pinned the ticket to, and who, last", () => {
    const pinned = facts({ run, ticket: { key: "DEV-1", state: "queued", pin: "ann-mbp", pinned_by: "ana" }, events: [] });
    expect(pinned.at(-1)).toEqual({ label: "Pinned to", value: "ann-mbp, by ana" });
    expect(facts({ run, ticket, events: mine }).some((f) => f.label === "Pinned to")).toBe(false);
  });

  it("says what is not known yet", () => {
    const fresh = facts({ run, ticket: { key: "DEV-1", state: "building" }, events: [] });
    expect(fresh.map((f) => f.value)).toEqual(["Not yet", "Not yet", "0", "0", "0", "Not recorded", "Not recorded"]);
  });
});
