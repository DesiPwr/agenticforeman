import { describe, expect, it } from "vitest";
import type { AfmEvent, Report, TicketLine } from "@/api/types";
import { describeEvent, duration, filterLines, hiddenByDefault, money, runName, runSummary, runTotals, stateOf } from "./board";

const min = 60_000_000_000; // a minute in nanoseconds, as Go writes it
const tokens = { input_tokens: 0, cache_write_tokens: 0, cache_read_tokens: 0, output_tokens: 0 };

function line(over: Partial<TicketLine>): TicketLine {
  return { ticket: "T-1", state: "building", time_to_pr: 0, ci_rounds: 0, cost_usd: 0, peak_memory_bytes: 0, ...over };
}

function report(over: Partial<Report> = {}): Report {
  return {
    run: { id: 3, epic: "Billing", state: "finished" },
    tickets: [],
    lines: [
      line({ ticket: "T-12", state: "done", pr: 214, time_to_pr: 12 * min, ci_rounds: 2, cost_usd: 25.41 }),
      line({ ticket: "T-14", state: "done", pr: 215, time_to_pr: 8 * min, ci_rounds: 1, cost_usd: 13.15 }),
      line({ ticket: "T-15", state: "review", pr: 216, time_to_pr: 30 * min }),
      line({ ticket: "T-16", state: "stalled" }),
    ],
    usage: [
      { role: "architect", turns: 2, ...tokens, cost_usd: 0.52 },
      { ticket: "T-12", role: "builder", turns: 5, ...tokens, cost_usd: 25.41 },
    ],
    total_usage: { turns: 7, ...tokens, cost_usd: 39.08 },
    plan_approved_at: "2026-11-27T22:35:00Z",
    last_merged_at: "2026-11-28T00:18:00Z",
    ...over,
  };
}

describe("runTotals", () => {
  it("counts tickets and merges, the median time to PR, CI rounds, cost and plan to last merge", () => {
    const t = runTotals(report());
    expect(t.tickets).toBe(4);
    expect(t.merged).toBe(2);
    expect(t.medianToPR).toBe(12 * 60_000); // 8, 12 and 30 minutes
    expect(t.pullRequests).toBe(3);
    expect(t.ciRounds).toBe(3);
    expect(t.cost).toBeCloseTo(39.08);
    expect(t.architectCost).toBeCloseTo(0.52);
    expect(t.planToLastMerge).toBe(103 * 60_000);
  });

  it("takes the middle two's mean for an even count", () => {
    const t = runTotals(report({ lines: [line({ pr: 1, time_to_pr: 8 * min }), line({ pr: 2, time_to_pr: 12 * min })] }));
    expect(t.medianToPR).toBe(10 * 60_000);
  });

  it("has no median or plan to last merge before there is one", () => {
    const t = runTotals(report({ lines: [line({})], plan_approved_at: undefined, last_merged_at: undefined }));
    expect(t.medianToPR).toBeNull();
    expect(t.planToLastMerge).toBeNull();
    expect(t.merged).toBe(0);
  });
});

describe("filterLines", () => {
  const lines = report().lines;
  it.each([
    ["All", ["T-12", "T-14", "T-15", "T-16"]],
    ["Merged", ["T-12", "T-14"]],
    ["Review", ["T-15"]],
    ["Stalled", ["T-16"]],
    ["Building", []],
    ["Queued", []],
  ] as const)("%s", (filter, want) => {
    expect(filterLines(lines, filter).map((l) => l.ticket)).toEqual(want);
  });

  it("lists queued tickets under Queued, not Building", () => {
    const ls = [line({ ticket: "T-1", state: "building" }), line({ ticket: "T-2", state: "queued", wait_reason: "waits for T-1" })];
    expect(filterLines(ls, "Queued").map((l) => l.ticket)).toEqual(["T-2"]);
    expect(filterLines(ls, "Building").map((l) => l.ticket)).toEqual(["T-1"]);
  });
});

describe("runTotals queued", () => {
  it("counts the tickets queued", () => {
    const t = runTotals(report({ lines: [line({ state: "building" }), line({ state: "queued" }), line({ state: "queued" })] }));
    expect(t.tickets).toBe(3);
    expect(t.queued).toBe(2);
  });
});

describe("words", () => {
  it.each([
    [0, "0 min"],
    [30_000, "1 min"],
    [12 * 60_000, "12 min"],
    [103 * 60_000, "1h 43m"],
  ])("duration %d is %s", (ms, want) => {
    expect(duration(ms)).toBe(want);
  });

  it("writes money in dollars and cents", () => {
    expect(money(39.084)).toBe("$39.08");
  });

  it("names a ticket's state as a person says it", () => {
    expect(stateOf("done").label).toBe("Merged");
    expect(stateOf("building").label).toBe("Building");
    expect(stateOf("something_new").label).toBe("Something new");
  });

  it("sums a run up in a line", () => {
    expect(runSummary({ run: { id: 3, epic: "B", state: "finished" }, tickets: 2, merged: 2 })).toBe("2 of 2 merged");
    expect(runSummary({ run: { id: 2, epic: "B", state: "planned" }, tickets: 0, merged: 0 })).toBe("Planned, not started");
    expect(runSummary({ run: { id: 1, epic: "B", state: "running" }, tickets: 0, merged: 0 })).toBe("No tickets yet");
  });

  it("names a run by its epic and its first three tickets", () => {
    const run = (epic: string, keys?: string[]) => ({ run: { id: 23, epic, state: "running" }, keys, tickets: keys?.length ?? 0, merged: 0 });
    expect(runName(run("XY-3508", ["XY-4745", "XY-4743"]))).toBe("XY-3508 · XY-4745, XY-4743");
    expect(runName(run("XY-3508", ["A-1", "A-2", "A-3", "A-4", "A-5"]))).toBe("XY-3508 · A-1, A-2, A-3 +2 more");
    expect(runName(run("XY-3508", ["A-1", "A-2", "A-3"]))).toBe("XY-3508 · A-1, A-2, A-3");
    expect(runName(run("XY-3508"))).toBe("XY-3508");
    expect(runName(run("", ["XY-4573"]))).toBe("XY-4573");
    expect(runName(run(""))).toBe("");
  });

  it("hides a run that planned no tickets, or stopped with none merged", () => {
    const run = (state: string, tickets: number, merged: number) => ({ run: { id: 1, epic: "E", state }, tickets, merged });
    expect(hiddenByDefault(run("planned", 0, 0))).toBe(true);
    expect(hiddenByDefault(run("finished", 0, 0))).toBe(true);
    expect(hiddenByDefault(run("stopped", 3, 0))).toBe(true);
    expect(hiddenByDefault(run("stopped", 3, 1))).toBe(false);
    expect(hiddenByDefault(run("running", 3, 0))).toBe(false);
    expect(hiddenByDefault(run("planned", 2, 0))).toBe(false);
  });
});

describe("badge colours", () => {
  function luminance(hex: string): number {
    const [r = 0, g = 0, b = 0] = [1, 3, 5]
      .map((i) => parseInt(hex.slice(i, i + 2), 16) / 255)
      .map((v) => (v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4));
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  }
  function ratio(a: string, b: string): number {
    const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x) as [number, number];
    return (hi + 0.05) / (lo + 0.05);
  }
  it.each(["done", "building", "queued", "review", "stalled", "held", "interrupted", "closed", "running", "finished", "planned", "stopped", "new_one"])(
    "%s passes 4.5:1",
    (s) => {
      const [fg, bg] = [...stateOf(s).badge.matchAll(/#[0-9A-F]{6}/gi)].map((m) => m[0]);
      expect(ratio(fg ?? "", bg ?? "")).toBeGreaterThanOrEqual(4.5);
    },
  );
});

describe("describeEvent", () => {
  function ev(kind: string, body = "", subject = "T-12"): AfmEvent {
    return { id: 1, run_id: 3, kind, subject, body, at: "2026-11-28T00:18:00Z" };
  }
  it.each([
    [ev("ticket_state", "review"), "T-12", "is now Review"],
    [ev("pr_opened", "#214"), "T-12", "opened pull request #214"],
    [ev("pr_merged"), "T-12", "merged"],
    [ev("ci_passed", '{"pr":214}'), "T-12", "CI passed"],
    [ev("ci_fix_round", '{"pr":214,"round":2}'), "T-12", "CI failed, fix round 2"],
    [ev("stalled", '{"reason":"tests kept failing"}'), "T-12", "stalled: tests kept failing"],
    [ev("run_ended", "finished", "run"), "Run", "finished"],
    [
      ev("checks_changed", '{"removed":["in-stack: afm-ss-integration"],"added":["in-stack: afm-ss-targeted"]}', "run"),
      "Run",
      "checks changed: removed in-stack: afm-ss-integration; added in-stack: afm-ss-targeted",
    ],
    [ev("checks_changed", '{"added":["make vet"]}', "run"), "Run", "checks changed: added make vet"],
    [ev("lease_granted"), "T-12", "lease granted"],
  ])("%o", (e, who, text) => {
    expect(describeEvent(e)).toMatchObject({ who, text });
  });

  it("leaves out what agents write turn by turn and the samplers' readings", () => {
    for (const kind of ["agent_text", "agent_tool_use", "resources_sampled", "usage_probed", "tool_call", "delivered"]) {
      expect(describeEvent(ev(kind))).toBeNull();
    }
  });
});
