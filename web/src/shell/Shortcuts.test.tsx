import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { App } from "@/App";
import { fakeClient } from "@/test/client";

const noEvents = () => () => {};

function setup() {
  const user = userEvent.setup();
  render(<App client={fakeClient()} events={noEvents} />);
  return user;
}

// A page other than the three the shortcuts go to, so a move shows.
const elsewhere = "#/work?view=epics";

describe("keyboard shortcuts (feature 34)", () => {
  it("focuses search on /", async () => {
    const user = setup();
    await user.keyboard("/");
    const search = screen.getByRole("searchbox", { name: "Search tickets" });
    expect(search).toHaveFocus();
    expect(search).toHaveValue("");
  });

  it.each([
    ["g n", "#/needs"],
    ["g w", "#/work"],
    ["g s", "#/setup"],
  ])("goes to a page on %s", async (keys, hash) => {
    const user = setup();
    window.location.hash = elsewhere;
    await user.keyboard(keys.replace(" ", ""));
    expect(window.location.hash).toBe(hash);
  });

  it("ignores a second key that names no page, and a lone one", async () => {
    const user = setup();
    window.location.hash = elsewhere;
    await user.keyboard("gx");
    await user.keyboard("w");
    expect(window.location.hash).toBe(elsewhere);
  });

  it("lists the shortcuts in a dialog on ? that closes on Escape", async () => {
    const user = setup();
    await user.keyboard("?");
    const dialog = screen.getByRole("dialog", { name: "Keyboard shortcuts" });
    for (const what of ["Focus search", "Go to Needs you", "Go to Work", "Go to Setup", "Show these shortcuts"]) {
      expect(within(dialog).getByText(what)).toBeInTheDocument();
    }
    expect(within(dialog).getByRole("button", { name: "Close" })).toHaveFocus();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("opens the dialog from a button reachable by Tab, and gives focus back on close", async () => {
    const user = setup();
    const open = screen.getByRole("button", { name: "Keyboard shortcuts" });
    expect(open).toHaveAttribute("aria-keyshortcuts", "?");
    await user.click(open);
    expect(screen.getByRole("dialog", { name: "Keyboard shortcuts" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(open).toHaveFocus();
  });

  it("names each shortcut on the control it reaches", () => {
    setup();
    expect(screen.getByRole("searchbox", { name: "Search tickets" })).toHaveAttribute("aria-keyshortcuts", "/");
    const nav = screen.getByRole("navigation", { name: "Main" });
    expect(within(nav).getByRole("link", { name: /^Needs you/ })).toHaveAttribute("aria-keyshortcuts", "g n");
    expect(within(nav).getByRole("link", { name: /^Work/ })).toHaveAttribute("aria-keyshortcuts", "g w");
    expect(within(nav).getByRole("link", { name: /^Setup/ })).toHaveAttribute("aria-keyshortcuts", "g s");
  });

  it("never fires while typing in a field", async () => {
    const user = setup();
    window.location.hash = elsewhere;
    const search = screen.getByRole("searchbox", { name: "Search tickets" });
    await user.click(search);
    await user.keyboard("gw/?gs");
    expect(search).toHaveValue("gw/?gs");
    expect(window.location.hash).toBe(elsewhere);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("leaves keys with a modifier to the browser", async () => {
    const user = setup();
    window.location.hash = elsewhere;
    await user.keyboard("{Control>}g{/Control}w");
    expect(window.location.hash).toBe(elsewhere);
  });
});
