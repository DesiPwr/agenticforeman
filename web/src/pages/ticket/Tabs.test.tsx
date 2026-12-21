import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { ApiClient } from "@/api/client";
import type { AgentSession, OutputItem } from "@/api/types";
import { expectScrolls } from "@/test/scroll";
import type { CIRound, FindingRow, Step } from "./model";
import { Agents, CITable, Findings, Timeline } from "./Tabs";

// Each tab's list sits in the ticket card under its tab list, which plays
// the card's header; the tests render the tab list's stand-in beside it.
const n = 500;
const many = <T,>(f: (i: number) => T): T[] => Array.from({ length: n }, (_, i) => f(i));
const header = () => <h2>Ticket detail</h2>;

const usage = { turns: 1, input_tokens: 0, cache_write_tokens: 0, cache_read_tokens: 0, output_tokens: 0, cost_usd: 0 };
const session = (i: number): AgentSession => ({
  session: `s-${i}`,
  run_id: 4,
  ticket: "DEV-12",
  role: "builder",
  runtime: "claude",
  started_at: "2026-12-09T10:00:00Z",
  ended_at: "",
  turns: 1,
  usage,
});

describe("ticket page tabs with long lists", () => {
  it("keeps 500 timeline steps in a body that scrolls", () => {
    const steps: Step[] = many((i) => ({ at: "2026-12-09T10:00:00Z", title: `step ${i}`, detail: "", tone: "build" }));
    render(
      <>
        {header()}
        <Timeline steps={steps} />
      </>,
    );
    const list = screen.getByRole("list", { name: "Timeline" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(n);
    expectScrolls(list, screen.getByRole("heading", { name: "Ticket detail" }));
  });

  it("keeps 500 CI rounds in a body that scrolls", () => {
    const rounds: CIRound[] = many((i) => ({ round: `${i}`, head: "a17e3c2", checks: "Unit", action: "fix round" }));
    render(
      <>
        {header()}
        <CITable rounds={rounds} />
      </>,
    );
    const table = screen.getByRole("table", { name: "CI rounds" });
    expect(within(table).getAllByRole("row")).toHaveLength(n + 1);
    expectScrolls(table, screen.getByRole("heading", { name: "Ticket detail" }));
  });

  it("keeps 500 findings in a body that scrolls", () => {
    const rows: FindingRow[] = many((i) => ({ source: "QA", severity: "Blocking", where: "", text: `finding ${i}`, status: "Open" }));
    render(
      <>
        {header()}
        <Findings rows={rows} />
      </>,
    );
    const list = screen.getByRole("list", { name: "Findings" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(n);
    expectScrolls(list, screen.getByRole("heading", { name: "Ticket detail" }));
  });

  it("keeps 500 agent sessions in a body that scrolls, and 500 lines of output in its own", async () => {
    const items: OutputItem[] = many((i) => ({ id: i + 1, kind: "text", text: `line ${i}`, at: "2026-12-09T10:00:00Z" }));
    const client = { agentOutput: vi.fn(async (s: string) => ({ session: s, items, next: n, more: false })) } as unknown as ApiClient;
    render(
      <>
        {header()}
        <Agents client={client} sessions={many(session)} tick={0} />
      </>,
    );
    const sessions = screen.getByRole("list", { name: "Agent sessions" });
    expect(within(sessions).getAllByRole("listitem")).toHaveLength(n);
    expectScrolls(sessions, screen.getByRole("heading", { name: "Ticket detail" }));

    const [view] = screen.getAllByRole("button", { name: "View output" });
    if (!view) throw new Error("no View output button");
    await userEvent.setup().click(view);
    const log = await screen.findByRole("log", { name: "Output of Builder" });
    await within(log).findByText(`line ${n - 1}`);
    expect(log).toHaveAttribute("data-scroll-body");
    expectScrolls(log, screen.getByRole("heading", { name: "Ticket detail" }));
    // The output is outside the sessions' body, so it does not scroll away with them.
    expect(sessions.closest("[data-scroll-body]")).not.toContainElement(log);
  });
});
