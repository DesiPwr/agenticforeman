import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import { ApiError } from "@/api/client";
import type { PlanDecision } from "@/api/types";
import { fakeClient } from "@/test/client";

const at = "2026-11-28T09:00:00Z";

// One decision of each kind, newest first, as GET /runs/4/decisions answers.
const decisions: PlanDecision[] = [
  { id: 6, kind: "stall", question: "DEV-5 stalled. Retry it, split it, or hold it?", answer: "retry", reason: "CI was flaky", tickets: ["DEV-5"], at },
  { id: 5, kind: "change", question: "Accept or refuse DEV-4's request 1 to change the api contract v1?", answer: "accepted v2", reason: "the field is needed", tickets: ["DEV-4", "DEV-3"], at },
  { id: 4, kind: "contract", question: "Freeze or refuse the api contract v2?", answer: "refused", reason: "it breaks DEV-4", tickets: ["DEV-3"], at },
  { id: 3, kind: "contract", question: "Freeze or refuse the api contract v1?", answer: "frozen v1", reason: "it fits every consumer", tickets: ["DEV-3", "DEV-4"], at },
  { id: 2, kind: "lease", question: "Grant or refuse DEV-4's claim on api (request 2)?", answer: "refused", reason: "DEV-3 holds it; wait", tickets: ["DEV-4"], at },
  { id: 1, kind: "lease", question: "Grant or refuse DEV-3's claim on api (request 1)?", answer: "granted", reason: "nobody else needs it", tickets: ["DEV-3"], at },
];

const runs = async () => [
  { run: { id: 4, epic: "Billing", state: "running" }, tickets: 3, merged: 0 },
  { run: { id: 3, epic: "Search", state: "done" }, tickets: 1, merged: 1 },
];

function setup(over: Parameters<typeof fakeClient>[0] = {}, hash = "#/work?run=4&view=decisions") {
  const client = fakeClient({ runs, decisions: vi.fn(async () => decisions), ...over });
  window.location.hash = hash;
  render(<App client={client} events={() => () => {}} />);
  return client;
}

// The decisions open in Work's side panel; Work's own run filter and
// alert sit beside it.
const panel = async (name = "Decisions of run 4") => within(await screen.findByRole("dialog", { name }));

const items = async () => within(await screen.findByRole("list", { name: "Decisions" })).getAllByRole("listitem");
const questions = async () => (await items()).map((li) => within(li).getByRole("heading").textContent);

describe("decisions page", () => {
  it("lists every decision of the run newest first, with its request, decision, reason and tickets", async () => {
    const client = setup();
    expect(await screen.findByRole("heading", { level: 1, name: "Decisions" })).toBeInTheDocument();
    expect(client.decisions).toHaveBeenCalledWith(4);
    expect(await questions()).toEqual(decisions.map((d) => d.question));
    const [stall, change, refusedContract, frozen, refusedLease, granted] = await items();
    expect(granted).toHaveTextContent("Lease");
    expect(granted).toHaveTextContent("Decided: granted");
    expect(granted).toHaveTextContent("Why: nobody else needs it");
    expect(refusedLease).toHaveTextContent("Decided: refused");
    expect(refusedLease).toHaveTextContent("Why: DEV-3 holds it; wait");
    expect(frozen).toHaveTextContent("Contract");
    expect(frozen).toHaveTextContent("Decided: frozen v1");
    expect(refusedContract).toHaveTextContent("Decided: refused");
    expect(refusedContract).toHaveTextContent("Why: it breaks DEV-4");
    expect(change).toHaveTextContent("Change request");
    expect(change).toHaveTextContent("Decided: accepted v2");
    expect(stall).toHaveTextContent("Stalled ticket");
    expect(stall).toHaveTextContent("Decided: retry");
    expect(within(change as HTMLElement).getAllByRole("link").map((a) => a.textContent)).toEqual(["DEV-4", "DEV-3"]);
    expect(within(screen.getByRole("navigation", { name: "Main" })).getByRole("link", { name: "Work" })).toHaveAttribute("aria-current", "page");
  });

  it("links each decision to the tickets it affects in its run", async () => {
    setup();
    const [stall] = await items();
    expect(within(stall as HTMLElement).getByRole("link", { name: "DEV-5" })).toHaveAttribute("href", "#/work?ticket=DEV-5&run=4");
  });

  it.each([
    ["lease", "Lease", [2, 1]],
    ["contract", "Contract", [4, 3]],
    ["change", "Change request", [5]],
    ["stall", "Stalled ticket", [6]],
  ])("filters by kind: %s", async (_kind, label, ids) => {
    const user = userEvent.setup();
    setup();
    await items();
    await user.selectOptions(screen.getByRole("combobox", { name: "Kind" }), label);
    expect(await questions()).toEqual(ids.map((id) => decisions.find((d) => d.id === id)?.question));
  });

  it("filters by ticket, and by kind and ticket together", async () => {
    const user = userEvent.setup();
    setup();
    await items();
    const ticket = screen.getByRole("combobox", { name: "Ticket" });
    expect(within(ticket).getAllByRole("option").map((o) => o.textContent)).toEqual(["All tickets", "DEV-3", "DEV-4", "DEV-5"]);
    await user.selectOptions(ticket, "DEV-4");
    expect(await questions()).toEqual([5, 3, 2].map((id) => decisions.find((d) => d.id === id)?.question));
    await user.selectOptions(screen.getByRole("combobox", { name: "Kind" }), "Lease");
    expect(await questions()).toEqual([decisions.find((d) => d.id === 2)?.question]);
  });

  it("says when no decision matches the filters", async () => {
    const user = userEvent.setup();
    setup();
    await items();
    await user.selectOptions(screen.getByRole("combobox", { name: "Ticket" }), "DEV-5");
    await user.selectOptions(screen.getByRole("combobox", { name: "Kind" }), "Lease");
    expect(screen.getByText("No decisions match these filters.")).toBeInTheDocument();
  });

  it("reads the latest run with none named, and moves to the run picked", async () => {
    const user = userEvent.setup();
    const client = setup({}, "#/work?view=decisions");
    await items();
    expect(client.decisions).toHaveBeenCalledWith("latest");
    await user.selectOptions((await panel("Decisions")).getByRole("combobox", { name: "Run" }), "Run 3 · Search");
    expect(window.location.hash).toBe("#/work?run=3&view=decisions");
  });

  it("says when the run has no decisions yet", async () => {
    setup({ decisions: async () => [] });
    expect(await screen.findByText("The architect has made no decisions in this run yet.")).toBeInTheDocument();
  });

  it("says why the decisions could not be read", async () => {
    setup({ decisions: async () => Promise.reject(new ApiError(404, "run 4: not found")) });
    expect(await (await panel()).findByRole("alert")).toHaveTextContent("run 4: not found");
  });
});
