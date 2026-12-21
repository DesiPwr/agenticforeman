import { act, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import type { EventOptions } from "@/api/events";
import type { Activity, Epic, NeedItem } from "@/api/types";
import { clock } from "@/pages/intake/model";
import { needHref } from "@/pages/intake/needs";
import { fakeClient } from "@/test/client";

const since = "2026-12-10T13:17:00Z";
const hm = (iso: string) => clock(iso);

// The fixtures are shaped as GET /epics/{epic} writes them
// (internal/api/activity.go).
const planning: Activity = {
  now: { who: "afm", agent: "architect", text: "afm's architect is planning 12 tickets", since },
  next: { who: "you", text: "you approve the plan here" },
  feed: [],
};

const plan: NeedItem = { kind: "plan", text: "run 7's plan waits for approval", count: 1, run: 7 };

const building: Activity = {
  now: { who: "afm", agent: "builder", text: "afm's builders are building 1 ticket (SHOP-2); 1 waits (SHOP-3: waits for SHOP-2)", since },
  next: { who: "you", text: "you: Approve the plan: run 7's plan waits for approval (1 thing waits on you)", link: plan },
  feed: [
    { run: 7, ticket: "SHOP-2", agent: "builder", text: "Builder reported done", at: "2026-12-10T13:40:00Z" },
    { run: 7, ticket: "SHOP-3", agent: "qa", text: "QA passed", at: "2026-12-10T13:30:00Z" },
  ],
  problem: { text: "SHOP-4 stalled: no progress for 30 minutes", at: since, then: "afm waits for you: resume or drop it on its page" },
};

const epic = (activity: Activity, over: Partial<Epic> = {}): Epic => ({
  epic: "SHOP-1", path: "/src/product/docs/shop.md", name: "shop", stage: "planning", open: 0, waiting: 0, created: 12, built: 0, auto_apply: false,
  to_build: [], can_build: false, questions: [], drafts: [], changes: [], applied: [], repos: [], versions: [],
  needs_me: { count: 0, items: [] }, activity, ...over,
});

// liveEvents is a stand-in for the server's streams: it keeps each
// subscription so a test can send an event or a reconnect down it.
function liveEvents() {
  const subs: EventOptions[] = [];
  const subscribe = (o: EventOptions) => {
    subs.push(o);
    return () => {
      subs.splice(subs.indexOf(o), 1);
    };
  };
  const homeChanged = (id: number) =>
    act(() => {
      for (const s of subs.filter((x) => x.home)) s.onEvent({ id, run_id: 0, kind: "home_changed", subject: "", body: "", at: since });
    });
  return { subscribe, subs, homeChanged };
}

// panel is the epic's side panel on Work.
const panel = () => screen.findByRole("dialog", { name: "Epic SHOP-1" });

afterEach(() => {
  vi.restoreAllMocks();
});

describe("Now and Next on the epic panel", () => {
  it("feature 2: says who acts now, on what and since when, and what comes next", async () => {
    window.location.hash = "#/work?epic=SHOP-1";
    render(<App client={fakeClient({ epic: async () => epic(planning) })} events={() => () => {}} />);
    const shop = await panel();
    const now = await within(shop).findByRole("status", { name: "Now" });
    expect(now).toHaveTextContent(`Now: afm's architect is planning 12 tickets, since ${hm(since)}`);
    expect(within(shop).getByRole("status", { name: "Next" })).toHaveTextContent("Next: you approve the plan here");
    expect(within(shop).queryByRole("list", { name: "Latest steps" })).not.toBeInTheDocument();
  });

  it("links the person's turn, shows a problem with when and what next, and a feed linking each ticket's timeline", async () => {
    window.location.hash = "#/work?epic=SHOP-1";
    render(<App client={fakeClient({ epic: async () => epic(building, { stage: "building" }) })} events={() => () => {}} />);
    const shop = await panel();
    const next = await within(shop).findByRole("status", { name: "Next" });
    expect(within(next).getByRole("link")).toHaveAttribute("href", "#/needs?plan=7");
    expect(within(shop).getByRole("alert", { name: "Problem" })).toHaveTextContent(
      `SHOP-4 stalled: no progress for 30 minutes (at ${hm(since)}). afm waits for you: resume or drop it on its page`,
    );
    const feed = within(shop).getByRole("list", { name: "Latest steps" });
    const steps = within(feed).getAllByRole("listitem");
    expect(steps.map((s) => s.textContent)).toEqual([
      `${hm("2026-12-10T13:40:00Z")} SHOP-2 builder: Builder reported done`,
      `${hm("2026-12-10T13:30:00Z")} SHOP-3 qa: QA passed`,
    ]);
    expect(within(steps[0] as HTMLElement).getByRole("link", { name: "SHOP-2" })).toHaveAttribute("href", "#/work?ticket=SHOP-2&run=7");
  });

  it("feature 11: planning progress sits at the top of the epic's panel and moves on when the server's stream says so", async () => {
    window.location.hash = "#/work?epic=SHOP-1";
    const ev = liveEvents();
    const reads = [
      epic(planning),
      epic({ ...planning, now: { who: "you", text: "run 7's plan waits for your approval", since, link: plan } }, { stage: "plan waiting for approval" }),
    ];
    const read = vi.fn(async () => reads[Math.min(read.mock.calls.length - 1, reads.length - 1)] as Epic);
    render(<App client={fakeClient({ epic: read })} events={ev.subscribe} />);
    const shop = await panel();
    const now = await within(shop).findByRole("status", { name: "Now" });
    expect(now).toHaveTextContent("afm's architect is planning 12 tickets");
    expect(within(shop).getByRole("status", { name: "Next" })).toHaveTextContent("you approve the plan here");
    const stages = within(shop).getByRole("list", { name: "Stages" });
    expect(now.compareDocumentPosition(stages) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(ev.subs.some((s) => s.home)).toBe(true);
    ev.homeChanged(1);
    await waitFor(() => expect(within(shop).getByRole("status", { name: "Now" })).toHaveTextContent("run 7's plan waits for your approval"));
    expect(within(within(shop).getByRole("status", { name: "Now" })).getByRole("link")).toHaveAttribute("href", "#/needs?plan=7");
  });
});

describe("Needs me on the epic panel", () => {
  it("links each item to where the person does it", async () => {
    window.location.hash = "#/work?epic=SHOP-1";
    const question: NeedItem = { kind: "question", text: "Do carts expire?", count: 1, decision: 3 };
    const read = async () => epic(planning, { needs_me: { count: 2, items: [question, plan] } });
    render(<App client={fakeClient({ epic: read })} events={() => () => {}} />);
    const shop = await panel();
    const list = await within(shop).findByRole("list", { name: "Needs me" });
    expect(within(list).getByRole("link", { name: "Answer: Do carts expire?" })).toHaveAttribute("href", "#/needs");
    expect(within(list).getByRole("link", { name: "Approve the plan: run 7's plan waits for approval" })).toHaveAttribute("href", "#/needs?plan=7");
  });
});

describe("needHref", () => {
  const of = { epic: "SHOP-1", followed: true };
  const item = (over: Partial<NeedItem>): NeedItem => ({ kind: "question", text: "t", count: 1, ...over });

  it.each([
    ["a question, in Needs you", item({ kind: "question", decision: 3 }), "#/needs"],
    ["drafts to approve, in Needs you's drafts panel", item({ kind: "approve" }), "#/needs?drafts=SHOP-1"],
    ["a plan, in Needs you's plan panel", item({ kind: "plan", run: 7 }), "#/needs?plan=7"],
    ["a plan with no run, in Needs you", item({ kind: "plan" }), "#/needs"],
    ["a merge, at its pull request", item({ kind: "merge", ticket: "SHOP-2", run: 7, url: "https://github.com/o/r/pull/5" }), "https://github.com/o/r/pull/5"],
    ["a merge with no pull request, in its ticket's panel", item({ kind: "merge", ticket: "SHOP-2", run: 7 }), "#/work?ticket=SHOP-2&run=7"],
    ["a review, at its pull request", item({ kind: "review", ticket: "SHOP-2", url: "https://github.com/o/r/pull/6" }), "https://github.com/o/r/pull/6"],
    ["a held ticket, in its panel", item({ kind: "held", ticket: "SHOP-4", run: 7 }), "#/work?ticket=SHOP-4&run=7"],
    ["a ticket QA sent back, in its latest run", item({ kind: "qa", ticket: "SHOP-5" }), "#/work?ticket=SHOP-5"],
  ])("links %s", (_name, need, want) => {
    expect(needHref(need, of)).toBe(want);
  });
});
