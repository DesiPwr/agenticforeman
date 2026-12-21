import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Performance } from "@/api/types";
import { expectScrolls } from "@/test/scroll";
import { RunPerformance } from "./RunPerformance";

const min = 60 * 1_000_000_000;

const perf = (): Performance => ({
  from: "2026-12-01T09:00:00Z",
  to: "2026-12-01T12:15:00Z",
  wall_clock: 195 * min,
  working: 155 * min,
  waiting_on_people: 40 * min,
  neither: 0,
  ticket_working: 355 * min,
  ticket_waiting: 320 * min,
  ticket_stalled: 30 * min,
  finished: 1,
  tickets_per_day: 9.29,
  tickets: [
    { ticket: "DEV-2", total: 270 * min, steps: { build: 150 * min, held: 90 * min, stalled: 30 * min }, slowest: "build", ci_rounds: 0, cost_usd: 2 },
  ],
  concurrency: { builders: 2, max_agents: 6, avg_agents: 2, peak_agents: 3, idle_plan: 0.04, idle_capacity: 0.04, idle_no_work: 0.36 },
  resources: {
    samples: 3,
    cpus: 8,
    memory_bytes: 16 * 2 ** 30,
    docker_bytes: 8 * 2 ** 30,
    peak_cpu_percent: 300,
    avg_cpu_percent: 200,
    peak_memory_bytes: 8 * 2 ** 30,
    avg_memory_bytes: 6 * 2 ** 30,
    stacks: [{ ticket: "DEV-1", peak_memory_bytes: 2 * 2 ** 30 }],
  },
  stalls: [{ ticket: "DEV-2", reason: "no report", lost: 30 * min }],
});

describe("RunPerformance", () => {
  it("shows the wall clock, each ticket's steps, concurrency, resources and stalls", () => {
    render(<RunPerformance perf={perf()} />);
    const section = screen.getByRole("region", { name: "Performance" });
    expect(section).toHaveTextContent("Wall clock 3h 15m, first build to last merge");
    expect(section).toHaveTextContent("Working 2h 35m, waiting on people 40 min, neither 0 min");
    expect(section).toHaveTextContent("Tickets finished: 1, 9.3 per day of working time");
    expect(section).toHaveTextContent("2 builders and 6 agents allowed; 2.0 agents running on average, 3 at peak");
    expect(section).toHaveTextContent("Builders idle 44%: 4% held back by the plan, 4% waiting for capacity, 36% with nothing left to start");
    expect(section).toHaveTextContent("Machine 8 CPUs, 16.0 GB memory, Docker 8.0 GB");
    expect(section).toHaveTextContent("Stack peak memory: DEV-1 2.0 GB");
    expect(section).toHaveTextContent("DEV-2: 30 min, no report");
    const row = within(screen.getByRole("table", { name: "Time per ticket" })).getAllByRole("row")[1];
    expect(row).toHaveTextContent("DEV-24h 30m2h 30m");
    expect(row).toHaveTextContent("Build0$2.00");
  });

  it("keeps 500 stalls in a body that scrolls under its heading, as a ticket can stall again and again", () => {
    const stalls = Array.from({ length: 500 }, (_, i) => ({ ticket: `DEV-${i}`, reason: "no report", lost: min }));
    render(<RunPerformance perf={{ ...perf(), stalls }} />);
    const list = screen.getByRole("list", { name: "Lost to stalls" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(500);
    expectScrolls(list, screen.getByRole("heading", { name: "Lost to stalls" }));
  });

  it("says so when nothing has built", () => {
    render(<RunPerformance perf={{ ...perf(), from: undefined, to: undefined }} />);
    expect(screen.getByRole("region", { name: "Performance" })).toHaveTextContent("No ticket has started building.");
  });
});
