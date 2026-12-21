import { describe, expect, it } from "vitest";
import type { Machine, PlanWindow } from "@/api/types";
import { cpus, heaviestFirst, limits, machineRows, timeTo, windowView } from "./model";

const gib = 2 ** 30;
const now = Date.parse("2026-11-28T10:00:00Z");

describe("heaviestFirst", () => {
  it("puts the most memory first, then the most CPU, then by name", () => {
    const rows = [
      { name: "qa-T-2", cpu_percent: 10, memory_bytes: 1 * gib },
      { name: "builder-T-1", cpu_percent: 5, memory_bytes: 3 * gib },
      { name: "reviewer", cpu_percent: 90, memory_bytes: 1 * gib },
      { name: "builder-T-3", cpu_percent: 10, memory_bytes: 1 * gib },
    ];
    expect(heaviestFirst(rows, (r) => r.name).map((r) => r.name)).toEqual(["builder-T-1", "reviewer", "builder-T-3", "qa-T-2"]);
  });

  it("leaves the list it was given as it was", () => {
    const rows = [
      { name: "a", cpu_percent: 0, memory_bytes: 1 },
      { name: "b", cpu_percent: 0, memory_bytes: 2 },
    ];
    heaviestFirst(rows, (r) => r.name);
    expect(rows.map((r) => r.name)).toEqual(["a", "b"]);
  });
});

describe("windowView", () => {
  it("shows the share used and the time to its reset", () => {
    const w: PlanWindow = { name: "seven_day", model: "all models", used: 0.784, resets_at: "2026-11-30T12:30:00Z" };
    expect(windowView(w, now)).toEqual({ label: "7-day window", model: "all models", used: "78%", pct: 78, resets: "resets in 2d 2h" });
  });

  it("says a window with no figure has none, rather than 0%", () => {
    const w: PlanWindow = { name: "five_hour", model: "all models", used: null, resets_at: "2026-11-28T09:00:00Z" };
    expect(windowView(w, now)).toEqual({
      label: "5-hour window",
      model: "all models",
      used: "No figure yet",
      pct: null,
      resets: "reset 1h 0m ago; the next agent turn reports a figure",
    });
  });

  it("names a model's own window by its span", () => {
    const w: PlanWindow = { name: "seven_day_fable", model: "Fable", used: 0.2, resets_at: "2026-11-28T10:20:00Z" };
    expect(windowView(w, now)).toMatchObject({ label: "7-day window", model: "Fable", resets: "resets in 20 min" });
  });

  it("keeps a name it does not know", () => {
    const w: PlanWindow = { name: "monthly", model: "all models", used: 1.2, resets_at: "2026-11-28T10:00:20Z" };
    expect(windowView(w, now)).toMatchObject({ label: "monthly", used: "100%", pct: 100, resets: "resets in under a minute" });
  });
});

describe("timeTo", () => {
  it.each([
    [30_000, "under a minute"],
    [12 * 60_000, "12 min"],
    [125 * 60_000, "2h 5m"],
    [50 * 3_600_000, "2d 2h"],
  ])("writes %i ms as %s", (ms, want) => {
    expect(timeTo(ms)).toBe(want);
  });
});

describe("cpus", () => {
  it("writes a percent of one CPU as CPUs", () => {
    expect(cpus(250)).toBe("2.5 CPUs");
    expect(cpus(100)).toBe("1 CPU");
    expect(cpus(0)).toBe("0 CPUs");
  });
});

describe("machineRows", () => {
  it("shows use against the machine's size", () => {
    const m: Machine = { cpus: 8, memory_total_bytes: 16 * gib, cpu_percent: 200, memory_bytes: 4 * gib };
    expect(machineRows(m)).toEqual([
      { label: "CPU", value: "2 CPUs", note: "of 8", pct: 25 },
      { label: "Memory", value: "4.0 GB", note: "of 16.0 GB", pct: 25 },
    ]);
  });

  it("leaves out the share when the OS would not say the machine's size", () => {
    const m: Machine = { cpus: 0, memory_total_bytes: 0, cpu_percent: 50, memory_bytes: 512 * 2 ** 20 };
    expect(machineRows(m)).toEqual([
      { label: "CPU", value: "0.5 CPUs", note: "", pct: null },
      { label: "Memory", value: "512 MB", note: "", pct: null },
    ]);
  });

  it("shows Docker's memory beside the machine's, since a Mac caps Docker below its own", () => {
    const m: Machine = {
      cpus: 8,
      memory_total_bytes: 16 * gib,
      cpu_percent: 200,
      memory_bytes: 4 * gib,
      docker: { total_bytes: 8 * gib, used_bytes: 6 * gib },
    };
    expect(machineRows(m)[2]).toEqual({ label: "Docker memory", value: "6.0 GB", note: "of 8.0 GB", pct: 75 });
  });
});

describe("limits", () => {
  it("lists the run's plan usage limits", () => {
    expect(limits({ id: 4, epic: "E", state: "running", usage_max: 0.8, weekly_cap: 0.95 })).toEqual([
      { label: "No new ticket starts at", value: "80% plan usage" },
      { label: "The run stops at", value: "95% weekly usage" },
    ]);
  });

  it("has none before the run starts", () => {
    expect(limits({ id: 4, epic: "E", state: "planned" })).toEqual([]);
  });
});
