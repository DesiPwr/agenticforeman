import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { ApiClient } from "@/api/client";
import type { Subscribe } from "@/shell/useShell";
import { DecisionCard } from "./DecisionCard";
import { applied, run44 } from "./fixture";

// long is a 200-character unbroken string, as a file path in an option or
// in what afm did.
const long = (head: string) => `${head}${"x".repeat(200 - head.length)}`;

// Neither card below reads or listens: one is open, the other applied.
const client = {} as ApiClient;
const events: Subscribe = () => () => {};

describe("DecisionCard wrapping", () => {
  it("wraps a long unbroken option inside the card", () => {
    const option = long("convoy/migrations/");
    render(<DecisionCard client={client} events={events} decision={{ ...run44, options: [option, "Keep v2"] }} />);
    const options = screen.getByRole("list", { name: "Options" });
    const text = within(options).getByText(`1. ${option}`);
    expect(text).toHaveClass("min-w-0", "wrap-anywhere");
  });

  it("wraps a long unbroken step of what afm did inside the card", () => {
    const detail = long("internal/store/migrations/");
    const [first, ...rest] = applied.applied ?? [];
    if (!first) throw new Error("the fixture has no applied step");
    render(<DecisionCard client={client} events={events} decision={{ ...applied, applied: [{ ...first, detail }, ...rest] }} />);
    const step = within(screen.getByRole("list", { name: "What afm did" })).getAllByRole("listitem")[0];
    if (!step) throw new Error("no step");
    expect(step).toHaveClass("min-w-0");
    const text = within(step).getByText(new RegExp(detail)).closest("span");
    expect(text).toHaveClass("min-w-0", "wrap-anywhere");
  });
});
