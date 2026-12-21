import { render, renderHook, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { FeedItem } from "@/api/types";
import { NotifyButton } from "@/pages/needs/Panels";
import { useFeedAlerts } from "./alerts";

// FakeNotification stands in for the browser's Notification: new records
// what would show, and permission is the person's choice.
function fakeNotification(permission: NotificationPermission) {
  const shown: { title: string; body?: string }[] = [];
  const N = Object.assign(
    function (title: string, o?: NotificationOptions) {
      shown.push({ title, body: o?.body });
    },
    { permission, requestPermission: vi.fn(async () => "granted" as NotificationPermission) },
  );
  vi.stubGlobal("Notification", N);
  return { N, shown };
}

const item = (id: string, title: string, server = ""): FeedItem => ({ id, server, kind: "question", title }) as FeedItem;

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("Needs you alerts (once Home's)", () => {
  it("raises a browser notification for each new item, none for what waited when the page opened, and counts them in the title", () => {
    const { shown } = fakeNotification("granted");
    const { result, unmount } = renderHook(() => useFeedAlerts());
    result.current([item("1", "Answer: Do carts expire?")]);
    expect(shown).toEqual([]);
    expect(document.title).toBe("(1) afm");

    result.current([item("1", "Answer: Do carts expire?"), item("2", "Approve run 7's plan"), item("2", "Merge DEV-9", "team")]);
    expect(shown).toEqual([
      { title: "afm needs you", body: "Approve run 7's plan" },
      { title: "afm needs you", body: "Merge DEV-9" },
    ]);
    expect(document.title).toBe("(3) afm");

    // The same items read again raise nothing more.
    result.current([item("1", "Answer: Do carts expire?"), item("2", "Approve run 7's plan"), item("2", "Merge DEV-9", "team")]);
    expect(shown).toHaveLength(2);

    result.current([]);
    expect(document.title).toBe("afm");
    unmount();
  });

  it("raises nothing when the person has not allowed notifications", () => {
    const { shown } = fakeNotification("default");
    const { result } = renderHook(() => useFeedAlerts());
    result.current([]);
    result.current([item("1", "Answer: Do carts expire?")]);
    expect(shown).toEqual([]);
    expect(document.title).toBe("(1) afm");
  });

  it("puts the title back when the screen goes", () => {
    fakeNotification("granted");
    const { result, unmount } = renderHook(() => useFeedAlerts());
    result.current([item("1", "x")]);
    unmount();
    expect(document.title).toBe("afm");
  });
});

describe("NotifyButton", () => {
  beforeEach(() => {
    document.title = "afm";
  });

  it("asks the browser only when the person clicks, then goes", async () => {
    const user = userEvent.setup();
    const { N } = fakeNotification("default");
    render(<NotifyButton />);
    expect(N.requestPermission).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Notify me when something needs me" }));
    expect(N.requestPermission).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("button", { name: "Notify me when something needs me" })).toBeNull();
  });

  it.each(["granted", "denied"] as const)("is not offered once the person has %s it", (permission) => {
    fakeNotification(permission);
    render(<NotifyButton />);
    expect(screen.queryByRole("button", { name: "Notify me when something needs me" })).toBeNull();
  });

  it("is not offered in a browser without notifications", () => {
    vi.stubGlobal("Notification", undefined);
    render(<NotifyButton />);
    expect(screen.queryByRole("button", { name: "Notify me when something needs me" })).toBeNull();
  });
});
