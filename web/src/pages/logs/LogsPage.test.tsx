import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import { ApiError } from "@/api/client";
import type { LogLine, LogQuery, Report } from "@/api/types";
import { fakeClient } from "@/test/client";

const line = (id: number, level: string, message: string, ticket?: string): LogLine => ({
  id,
  run_id: 3,
  level,
  time: "2026-11-28T09:00:00Z",
  message,
  attrs: ticket ? { ticket, took: "3s" } : undefined,
});

// The run's whole log; the fake server filters and pages it as afm's does.
const log = [
  line(1, "INFO", "started", "T-12"),
  line(2, "WARN", "slow", "T-12"),
  line(3, "WARN", "rate limited", "T-14"),
  line(4, "ERROR", "push refused", "T-12"),
  line(5, "INFO", "run finished"),
];
const levels = ["DEBUG", "INFO", "WARN", "ERROR"];

function serve(run: number | "latest", q: LogQuery = {}, limit = 2) {
  const pass = log.filter(
    (l) => l.id > (q.after ?? 0) && (!q.level || levels.indexOf(l.level) >= levels.indexOf(q.level)) && (!q.ticket || l.attrs?.ticket === q.ticket),
  );
  const lines = pass.slice(0, limit);
  return { run_id: run === "latest" ? 3 : run, lines, next: lines.at(-1)?.id ?? q.after ?? 0, more: pass.length > limit };
}

const report = {
  run: { id: 3, epic: "T-40 Billing", state: "finished" },
  tickets: [],
  lines: [
    { ticket: "T-12", state: "done", time_to_pr: 0, ci_rounds: 0, cost_usd: 0, peak_memory_bytes: 0 },
    { ticket: "T-14", state: "review", time_to_pr: 0, ci_rounds: 0, cost_usd: 0, peak_memory_bytes: 0 },
  ],
  usage: [],
  total_usage: { turns: 0, input_tokens: 0, cache_write_tokens: 0, cache_read_tokens: 0, output_tokens: 0, cost_usd: 0 },
} satisfies Report;

function setup(hash = "#/setup?section=logs&run=3", over: Parameters<typeof fakeClient>[0] = {}) {
  const runLog = vi.fn(async (run: number | "latest", q?: LogQuery) => serve(run, q));
  const client = fakeClient({ runLog, report: async () => report, runs: async () => [{ run: report.run, tickets: 2, merged: 1 }], ...over });
  window.location.hash = hash;
  render(<App client={client} events={() => () => {}} />);
  return { runLog };
}

// The logs open in Setup's side panel, beside its sections.
const panel = async () => within(await screen.findByRole("dialog", { name: "Logs of run 3" }));

const messages = () =>
  within(screen.getByRole("table", { name: "Log lines" }))
    .getAllByRole("row")
    .slice(1)
    .map((r) => within(r).getAllByRole("cell")[2]?.textContent);

describe("logs page", () => {
  it("shows the first page of the run's log, under Setup in the menu", async () => {
    const { runLog } = setup();
    expect(await screen.findByRole("heading", { level: 1, name: "Logs · Run 3 · T-40 Billing" })).toBeInTheDocument();
    await waitFor(() => expect(messages()).toEqual(["started", "slow"]));
    expect(runLog).toHaveBeenCalledWith(3, {});
    const first = within(screen.getByRole("table", { name: "Log lines" })).getAllByRole("row")[1];
    if (!first) throw new Error("no first row");
    expect(first).toHaveTextContent("INFO");
    expect(within(first).getByRole("link", { name: "T-12" })).toHaveAttribute("href", "#/work?ticket=T-12&run=3");
    expect(first).toHaveTextContent("took=3s");
    expect(within(screen.getByRole("navigation", { name: "Main" })).getByRole("link", { name: "Setup" })).toHaveAttribute("aria-current", "page");
  });

  it("pages on with Load more, after the last line shown", async () => {
    const user = userEvent.setup();
    const { runLog } = setup();
    await waitFor(() => expect(messages()).toEqual(["started", "slow"]));
    await user.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() => expect(messages()).toEqual(["started", "slow", "rate limited", "push refused"]));
    expect(runLog).toHaveBeenLastCalledWith(3, { after: 2 });
    await user.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() => expect(messages()).toHaveLength(5));
    expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument();
  });

  it("filters by level and ticket, asking the server, and pages within the filter", async () => {
    const user = userEvent.setup();
    const { runLog } = setup();
    await waitFor(() => expect(messages()).toEqual(["started", "slow"]));
    const logs = await panel();
    await user.selectOptions(logs.getByRole("combobox", { name: "Level" }), "WARN");
    await waitFor(() => expect(messages()).toEqual(["slow", "rate limited"]));
    expect(runLog).toHaveBeenLastCalledWith(3, { level: "WARN" });
    await user.selectOptions(logs.getByRole("combobox", { name: "Ticket" }), "T-12");
    await waitFor(() => expect(messages()).toEqual(["slow", "push refused"]));
    expect(runLog).toHaveBeenLastCalledWith(3, { level: "WARN", ticket: "T-12" });
    expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument();
    await user.selectOptions(logs.getByRole("combobox", { name: "Ticket" }), "T-14");
    await user.selectOptions(logs.getByRole("combobox", { name: "Level" }), "ERROR");
    expect(await screen.findByText("No log lines match.")).toBeInTheDocument();
  });

  it("offers each ticket of the run in the ticket filter", async () => {
    setup();
    const ticket = await (await panel()).findByRole("combobox", { name: "Ticket" });
    await waitFor(() =>
      expect(within(ticket).getAllByRole("option").map((o) => o.textContent)).toEqual(["Every ticket", "T-12", "T-14"]),
    );
  });

  it("says why the log could not be read", async () => {
    setup("#/setup?section=logs&run=3", { runLog: async () => Promise.reject(new ApiError(404, "no run 3")) });
    expect(await (await panel()).findByRole("alert")).toHaveTextContent("no run 3");
  });
});
