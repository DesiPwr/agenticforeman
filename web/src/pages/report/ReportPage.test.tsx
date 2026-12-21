import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import { ApiError } from "@/api/client";
import type { Report, Run } from "@/api/types";
import { fakeClient } from "@/test/client";

const min = 60_000_000_000;
const tokens = { input_tokens: 1200, cache_write_tokens: 300, cache_read_tokens: 9000, output_tokens: 450 };
const billingRun: Run = { id: 3, epic: "T-40 Billing", state: "finished", repo: "acme/api", started_by: "sam" };
const searchRun: Run = { id: 4, epic: "T-41 Search", state: "running" };

// A finished run with something in every section, as GET /runs/3/report
// answers.
const billing: Report = {
  run: billingRun,
  tickets: [],
  states: { done: 1, review: 1, held: 1, stalled: 1 },
  events: 42,
  ready: [{ ticket: "T-14", pr: 215, ci: "green", opened_at: "2026-11-28T00:10:00Z" }],
  held: [{ ticket: "T-15", reason: "which tax rule applies?" }],
  stalled: [{ ticket: "T-16", reason: "the builder went quiet", kept: "worktree /w/t-16, recovery ref afm/rescue/t-16" }],
  questions: [{ id: 7, from: "builder-T-15", to: "operator", body: "May I change the invoice schema?", state: "open", asked: "" }],
  lines: [
    { ticket: "T-12", title: "a refunded invoice keeps its tax line", state: "done", pr: 214, time_to_pr: 12 * min, review_rounds: 1, ci_rounds: 2, cost_usd: 25.41, peak_memory_bytes: 1.6 * 2 ** 30 },
    { ticket: "T-14", title: "the CSV export shows the send date", state: "review", pr: 215, time_to_pr: 8 * min, review_rounds: 2, ci_rounds: 1, cost_usd: 13.15, peak_memory_bytes: 0 },
  ],
  usage: [
    { role: "architect", turns: 1, ...tokens, cost_usd: 0.52 },
    { ticket: "T-12", role: "builder", turns: 4, ...tokens, cost_usd: 20 },
    { ticket: "T-14", role: "builder", turns: 3, ...tokens, cost_usd: 10.5 },
    { ticket: "T-12", role: "reviewer", turns: 1, ...tokens, cost_usd: 5.41 },
  ],
  total_usage: { turns: 9, ...tokens, cost_usd: 39.08 },
  plan_start: { at: "", current: 0.12, weekly: 0.3 },
  plan_end: { at: "", current: 0.64, weekly: 0.41 },
  plan_approved_at: "2026-11-27T22:35:00Z",
  last_merged_at: "2026-11-28T00:18:00Z",
  markdown: "# Run 3: T-40 Billing\n\n## Needs you\n",
};

const quiet: Report = {
  run: searchRun,
  tickets: [],
  ready: [],
  held: [],
  stalled: [],
  questions: [],
  lines: [],
  usage: [],
  total_usage: { turns: 0, input_tokens: 0, cache_write_tokens: 0, cache_read_tokens: 0, output_tokens: 0, cost_usd: 0 },
  markdown: "# Run 4",
};

function setup(hash: string, over: Parameters<typeof fakeClient>[0] = {}) {
  const report = vi.fn(async (run: number | "latest") => (run === 3 ? billing : quiet));
  const client = fakeClient({
    report,
    runs: async () => [
      { run: searchRun, tickets: 0, merged: 0 },
      { run: billingRun, tickets: 2, merged: 1 },
    ],
    ...over,
  });
  window.location.hash = hash;
  render(<App client={client} events={() => () => {}} />);
  return { client, report };
}

const section = (name: string) => screen.findByRole("region", { name });

// The report opens in Setup's side panel, beside its sections, whose
// Checks say their own status.
const panel = async (name: string) => within(await screen.findByRole("dialog", { name }));

describe("reports page", () => {
  it("heads the page with the run the address names, under Setup in the menu", async () => {
    const { report } = setup("#/setup?section=reports&run=3");
    expect(await (await panel("Morning report of run 3")).findByRole("heading", { level: 1, name: "Morning report · Run 3 · T-40 Billing" })).toBeInTheDocument();
    expect(report).toHaveBeenCalledWith(3);
    expect(within(screen.getByRole("navigation", { name: "Main" })).getByRole("link", { name: "Setup" })).toHaveAttribute("aria-current", "page");
  });

  it("shows the latest run's report when the address names none", async () => {
    const { report } = setup("#/setup?section=reports");
    expect(await (await panel("Morning report, latest run")).findByRole("heading", { level: 1, name: "Morning report · Run 4 · T-41 Search" })).toBeInTheDocument();
    expect(report).toHaveBeenCalledWith("latest");
  });

  it("puts what needs a person first: pull requests, held, stalled and questions", async () => {
    setup("#/setup?section=reports&run=3");
    const needs = await section("Needs you");
    const ready = within(needs).getByRole("listitem", { name: "T-14" });
    expect(ready).toHaveTextContent("#215");
    expect(ready).toHaveTextContent("CI green");
    expect(within(ready).getByRole("link", { name: "T-14" })).toHaveAttribute("href", "#/work?ticket=T-14&run=3");
    expect(within(needs).getByRole("listitem", { name: "T-15" })).toHaveTextContent("which tax rule applies?");
    const stalled = within(needs).getByRole("listitem", { name: "T-16" });
    expect(stalled).toHaveTextContent("the builder went quiet");
    expect(stalled).toHaveTextContent("worktree /w/t-16, recovery ref afm/rescue/t-16");
    expect(within(needs).getByRole("listitem", { name: "builder-T-15" })).toHaveTextContent("May I change the invoice schema?");
    expect(within(needs).getByRole("heading", { name: "Pull requests to merge" })).toBeInTheDocument();
    expect(within(needs).getByRole("heading", { name: "Held" })).toBeInTheDocument();
    expect(within(needs).getByRole("heading", { name: "Stalled" })).toBeInTheDocument();
    expect(within(needs).getByRole("heading", { name: "Open questions" })).toBeInTheDocument();
  });

  it("says when nothing needs a person, and when the run has no tickets", async () => {
    setup("#/setup?section=reports&run=4");
    expect(await section("Needs you")).toHaveTextContent("Nothing needs you.");
    expect(await section("Tickets")).toHaveTextContent("No tickets.");
  });

  it("lists each ticket's line: state, pull request, time to it, rounds, cost and memory", async () => {
    setup("#/setup?section=reports&run=3");
    const table = within(await section("Tickets")).getByRole("table");
    const rows = within(table).getAllByRole("row");
    expect(rows).toHaveLength(3);
    const t12 = rows[1];
    if (!t12) throw new Error("no T-12 row");
    for (const text of ["T-12", "a refunded invoice keeps its tax line", "Merged", "#214", "12 min", "$25.41", "1.6 GB"]) {
      expect(t12).toHaveTextContent(text);
    }
    expect(within(t12).getAllByRole("cell").map((c) => c.textContent)).toContain("2");
    expect(rows[2]).toHaveTextContent("-");
  });

  it("totals the run: tiles, spend by role, tokens, events and plan usage", async () => {
    setup("#/setup?section=reports&run=3");
    const tiles = await screen.findByRole("region", { name: "Run totals" });
    expect(tiles).toHaveTextContent("$39.08");
    const roles = within(await section("Spend by role")).getAllByRole("row");
    expect(roles.map((r) => r.textContent)).toEqual(["RoleTurnsCost", "builder7$30.50", "reviewer1$5.41", "architect1$0.52"]);
    const totals = await section("Totals");
    expect(totals).toHaveTextContent("1 done, 1 held, 1 review, 1 stalled");
    expect(totals).toHaveTextContent("42 events");
    expect(totals).toHaveTextContent("1,200 input, 300 cache write, 9,000 cache read, 450 output tokens");
    expect(totals).toHaveTextContent("Plan usage 12% at start, 64% at end (weekly 30% to 41%)");
  });

  it("copies the report as Markdown", async () => {
    const user = userEvent.setup();
    setup("#/setup?section=reports&run=3");
    await user.click(await screen.findByRole("button", { name: "Copy as Markdown" }));
    expect(await navigator.clipboard.readText()).toBe(billing.markdown);
    expect((await panel("Morning report of run 3")).getByRole("status")).toHaveTextContent("Copied the report as Markdown.");
  });

  it("picks another run from the run list", async () => {
    const user = userEvent.setup();
    const { report } = setup("#/setup?section=reports&run=4");
    await screen.findByRole("heading", { level: 1, name: /Run 4/ });
    await user.selectOptions(await (await panel("Morning report of run 4")).findByRole("combobox", { name: "Run" }), "3");
    expect(window.location.hash).toBe("#/setup?section=reports&run=3");
    expect(await screen.findByRole("heading", { level: 1, name: /Run 3/ })).toBeInTheDocument();
    expect(report).toHaveBeenLastCalledWith(3);
  });

  it("says why a report could not be read", async () => {
    setup("#/setup?section=reports&run=9", { report: async () => Promise.reject(new ApiError(404, "no run 9")) });
    expect(await (await panel("Morning report of run 9")).findByRole("alert")).toHaveTextContent("no run 9");
  });
});
