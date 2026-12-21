import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ScrollBody } from "./scroll-body";

// jsdom lays nothing out, so each test gives the body its sizes: rows of
// 20px in a body 100px tall.
function sized(el: HTMLElement, rows: () => number) {
  let top = 0;
  const height = () => rows() * 20;
  Object.defineProperty(el, "clientHeight", { configurable: true, get: () => 100 });
  Object.defineProperty(el, "scrollHeight", { configurable: true, get: height });
  // A browser clamps scrollTop to what the content allows.
  Object.defineProperty(el, "scrollTop", {
    configurable: true,
    get: () => top,
    set: (v: number) => {
      top = Math.max(0, Math.min(v, height() - 100));
    },
  });
}

function List({ items, newest }: { items: number[]; newest: "top" | "bottom" }) {
  return (
    <ScrollBody label="Things" newest={newest} maxHeight={100}>
      <ul>
        {items.map((i) => (
          <li key={i}>{i}</li>
        ))}
      </ul>
    </ScrollBody>
  );
}

const range = (n: number) => Array.from({ length: n }, (_, i) => i);

describe("ScrollBody", () => {
  it("is a named, focusable region with a bounded height that scrolls", () => {
    render(<List items={range(500)} newest="top" />);
    const body = screen.getByRole("region", { name: "Things" });
    expect(body).toHaveAttribute("tabindex", "0");
    expect(body).toHaveStyle({ maxHeight: "100px", overflowY: "auto" });
  });

  it("stays at the newest at the top as items are added there", () => {
    let items = range(10);
    const { rerender } = render(<List items={items} newest="top" />);
    const body = screen.getByRole("region", { name: "Things" });
    sized(body, () => items.length);
    rerender(<List items={items} newest="top" />);
    items = [100, ...items];
    rerender(<List items={items} newest="top" />);
    expect(body.scrollTop).toBe(0);
  });

  it("keeps a person's place when they have scrolled away from the newest at the top", () => {
    let items = range(10);
    const { rerender } = render(<List items={items} newest="top" />);
    const body = screen.getByRole("region", { name: "Things" });
    sized(body, () => items.length);
    rerender(<List items={items} newest="top" />);
    body.scrollTop = 60;
    body.dispatchEvent(new Event("scroll"));
    items = [100, 101, ...items];
    rerender(<List items={items} newest="top" />);
    expect(body.scrollTop).toBe(100); // two rows of 20px went in above
  });

  it("follows the newest at the bottom while a person is there", () => {
    let items = range(10);
    const { rerender } = render(<List items={items} newest="bottom" />);
    const body = screen.getByRole("region", { name: "Things" });
    sized(body, () => items.length);
    rerender(<List items={items} newest="bottom" />);
    expect(body.scrollTop).toBe(100); // ten rows of 20px in a body of 100px
    items = [...items, 100];
    rerender(<List items={items} newest="bottom" />);
    expect(body.scrollTop).toBe(120);
  });

  it("leaves a person's place alone when they have scrolled up from the newest at the bottom", () => {
    let items = range(10);
    const { rerender } = render(<List items={items} newest="bottom" />);
    const body = screen.getByRole("region", { name: "Things" });
    sized(body, () => items.length);
    rerender(<List items={items} newest="bottom" />);
    body.scrollTop = 40;
    body.dispatchEvent(new Event("scroll"));
    items = [...items, 100];
    rerender(<List items={items} newest="bottom" />);
    expect(body.scrollTop).toBe(40);
  });
});
