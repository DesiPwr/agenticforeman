import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import type { EventOptions } from "@/api/events";
import type { AfmEvent, IntakeDoc, IntakeDraftResult, IntakeLedger, IntakeStatus } from "@/api/types";
import { fakeClient } from "@/test/client";

// Shaped as GET /intake/{id}/status and GET /intake/{id}/events write them
// (internal/api/intake.go, internal/app/intakestage.go).
const started = "2026-12-01T09:30:00Z";

function status(stage: IntakeStatus["stage"], over: Partial<IntakeStatus> = {}): IntakeStatus {
  return { id: 3, name: "prd-billing", version: "1.3", epic: "DEV-10", stage, open: 0, questions: [], ...over };
}

const ledger: IntakeLedger = { id: 3, rows: [], uncarried: [], flagged: [] };

function intakeEvent(id: number, kind: string, body: object, subject = "intake-review"): AfmEvent {
  return { id, run_id: 0, intake_id: 3, kind, subject, body: JSON.stringify(body), at: "2026-12-01T09:31:00Z" };
}

// streams keeps every subscription the page opens, so a test can send
// events down the intake's.
function streams() {
  const subs: EventOptions[] = [];
  const subscribe = (o: EventOptions) => {
    subs.push(o);
    return () => {};
  };
  const send = (e: AfmEvent) => act(() => subs.filter((s) => s.intake === 3).forEach((s) => s.onEvent(e)));
  return { subs, subscribe, send };
}

function setup(over: Parameters<typeof fakeClient>[0], hash: string) {
  const s = streams();
  window.location.hash = hash;
  render(<App client={fakeClient(over)} events={s.subscribe} />);
  return s;
}

// panel is the queries of intake 3's side panel in Needs you, so the
// screen around it is not searched.
const panel = () => within(screen.getByRole("dialog", { name: "Intake 3" }));

afterEach(() => vi.restoreAllMocks());

describe("an intake at work", () => {
  it("says it is reviewing, since when, and streams its agent's progress", async () => {
    const intakeStatus = vi.fn(async () => status("reviewing", { started_at: started }));
    const s = setup({ intakeStatus, intakeLedger: async () => ledger, intakeDrafts: async () => [] }, "#/needs?intake=3");
    const p = panel();
    const stageText = await p.findByRole("status", { name: "Stage" });
    expect(stageText).toHaveTextContent("Reviewing the requirements against the repo, since");
    expect(p.queryByRole("button", { name: "Review and draft" })).not.toBeInTheDocument();
    expect(s.subs.some((o) => o.intake === 3)).toBe(true);

    s.send(intakeEvent(1, "agent_text", { agent: "intake-review", kind: "text", text: "Reading section 4.2" }));
    s.send(intakeEvent(2, "agent_tool_use", { agent: "intake-review", kind: "tool_use", tool: "Grep" }));
    const activity = await p.findByRole("list", { name: "Activity" });
    expect(within(activity).getByText("Reading section 4.2")).toBeInTheDocument();
    expect(activity).toHaveTextContent("uses Grep");

    intakeStatus.mockResolvedValue(status("drafting", { started_at: started }));
    s.send(intakeEvent(3, "intake_stage", { stage: "drafting" }, ""));
    expect(await p.findByText(/Drafting the tickets and the ledger/)).toBeInTheDocument();
  });

  it("says a superseded version is history, and offers no drafting for it", async () => {
    setup({ intakeStatus: async () => status("superseded"), intakeLedger: async () => ledger, intakeDrafts: async () => [] }, "#/needs?intake=3");
    const p = panel();
    expect(await p.findByRole("status", { name: "Stage" })).toHaveTextContent("Superseded: a newer version");
    expect(p.queryByRole("button", { name: "Review and draft" })).not.toBeInTheDocument();
  });

  it("shows a failed review with its error, and lets it start again", async () => {
    const user = userEvent.setup();
    const intakeStatus = vi.fn(async () => status("failed", { started_at: started, error: "review: you have hit your usage limit" }));
    const draftIntake = vi.fn(async (): Promise<IntakeDraftResult> => ({ id: 3, waiting: false, uncarried: [], started: "reviewing" }));
    setup({ intakeStatus, intakeLedger: async () => ledger, intakeDrafts: async () => [], draftIntake }, "#/needs?intake=3");
    const p = panel();
    expect(await p.findByRole("status", { name: "Stage" })).toHaveTextContent("failed: review: you have hit your usage limit");
    await user.type(p.getByLabelText("Repo"), "web");
    intakeStatus.mockResolvedValue(status("reviewing", { started_at: started }));
    await user.click(p.getByRole("button", { name: "Review and draft" }));
    expect(draftIntake).toHaveBeenCalledWith(3, { repo: "web" });
    expect(await p.findByText(/Reviewing the requirements/)).toBeInTheDocument();
  });

  it("shows an intake in progress in the header, linking to it", async () => {
    const doc: IntakeDoc = { id: 3, name: "prd-billing", epic: "DEV-10", format: "markdown", version: "1.3", clauses: 490, by: "naresh", created: started };
    setup({ intakes: async () => [{ ...doc, stage: "reviewing", started_at: started }, { ...doc, id: 4, version: "1.2" }] }, "#/work");
    const link = await screen.findByRole("link", { name: "Intake prd-billing v1.3 reviewing" });
    expect(link).toHaveAttribute("href", "#/needs?intake=3");
    expect(screen.queryByRole("link", { name: /v1\.2/ })).not.toBeInTheDocument();
  });
});
