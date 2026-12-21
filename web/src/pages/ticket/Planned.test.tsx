import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { PlannedTicket } from "@/api/types";
import { PlannedView } from "./Planned";

// long is a 200-character unbroken string, as a file path in a criterion.
const long = (head: string) => `${head}${"x".repeat(200 - head.length)}`;

const planned: PlannedTicket = {
  summary: "fix(billing): a refund keeps its tax line",
  criteria: [long("convoy/migrations/")],
  criteria_source: "description",
  repo: long("acme/"),
  project: long("billing-"),
  role: "consumer",
  size: "S",
  produces: [],
  consumes: [long("billing.api.")],
  depends_on: [],
  builds_on: [],
  waits_for_tickets: [],
  waits_for_contracts: [],
  builds_on_base: [],
  order: 1,
  of: 1,
};

describe("PlannedView", () => {
  it("wraps long unbroken criteria, surfaces, repository and project inside the card", () => {
    render(<PlannedView planned={planned} />);
    const view = screen.getByRole("region", { name: "In the plan" });
    const criterion = within(within(view).getByRole("list", { name: "Acceptance criteria" })).getByRole("listitem");
    expect(criterion).toHaveClass("min-w-0", "wrap-anywhere");
    for (const text of [planned.repo, planned.project ?? "", `Consumes ${long("billing.api.")}`]) {
      const value = within(view).getByText(text).closest("dd");
      expect(value).toHaveClass("min-w-0", "wrap-anywhere");
    }
  });
});
