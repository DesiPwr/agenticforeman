import { expect } from "vitest";

// expectScrolls checks that a long list sits in a card body of bounded
// height that scrolls on its own, that a keyboard can reach it, and that
// the card's heading is outside it, so it stays in view while the body
// scrolls. It returns the body.
export function expectScrolls(list: HTMLElement, heading: HTMLElement): HTMLElement {
  const body = list.closest<HTMLElement>("[data-scroll-body]");
  if (!body) throw new Error("the list is not in a scrolling body");
  expect(body.style.overflowY).toBe("auto");
  expect(body.style.maxHeight).toMatch(/^\d+px$/);
  expect(body).toHaveAttribute("tabindex", "0");
  expect(body).not.toContainElement(heading);
  return body;
}
