import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import { ApiError } from "@/api/client";
import type { Epic, EpicMerges, MergePR } from "@/api/types";
import { fakeClient } from "@/test/client";

// The fixtures are shaped as GET /epics/{epic} and GET /epics/{epic}/merges
// write them (internal/api/epics.go, internal/api/merges.go).
function epic(over: Partial<Epic> = {}): Epic {
  return {
    epic: "ORBIT",
    path: "/src/product/docs/orbit.md",
    name: "orbit",
    stage: "building",
    open: 1,
    waiting: 2,
    created: 3,
    built: 0,
    auto_apply: false,
    to_build: [],
    can_build: false,
    questions: [],
    drafts: [],
    changes: [],
    applied: [],
    repos: ["acme/api", "acme/web"],
    versions: [],
    ...over,
  };
}

function pr(over: Partial<MergePR>): MergePR {
  return { ticket: "ORBIT-1", repo: "acme/api", run_id: 4, pr: 11, url: "https://github.com/acme/api/pull/11", title: "Invoices API",
    ci: "passed", qa: "passed", review: "passed", should_fix: [], mergeable: true, merge_state: "clean", ready: true, waits: [], order: 1, ...over };
}

const merges: EpicMerges = {
  epic: "ORBIT",
  ready: 2,
  stopped: [],
  repairs: [],
  prs: [
    pr({ should_fix: ["api.go:3: name the error"] }),
    pr({ ticket: "ORBIT-2", repo: "acme/web", pr: 7, url: "https://github.com/acme/web/pull/7", title: "Invoice page", order: 2 }),
    pr({ ticket: "ORBIT-3", pr: 12, title: "Refunds", ci: "failed", mergeable: true, merge_state: "unstable", ready: false,
      waits: ["CI failed: test"], doing: "fix round 1: the builder fixes the failing checks", order: 3 }),
  ],
};

// rows are the pull requests listed, not the findings listed inside them.
async function rows(p: Panel): Promise<[HTMLElement, HTMLElement, HTMLElement]> {
  const list = await p.findByRole("list", { name: "Pull requests" });
  const [a, b, c, ...rest] = within(list)
    .getAllByRole("listitem")
    .filter((li) => li.parentElement === list);
  if (!a || !b || !c || rest.length > 0) throw new Error("want three pull requests listed");
  return [a, b, c];
}

// Panel is the queries of the epic's side panel on Work.
type Panel = ReturnType<typeof setup>;

// setup opens the epic in Work's side panel and gives the queries of that
// panel, so the Work screen around it is not searched.
function setup(over: Parameters<typeof fakeClient>[0] = {}) {
  const client = fakeClient({ epic: async () => epic(), epicMerges: async () => merges, ...over });
  window.location.hash = "#/work?epic=ORBIT";
  render(<App client={client} events={() => () => {}} />);
  return within(screen.getByRole("dialog", { name: "Epic ORBIT" }));
}

afterEach(() => vi.restoreAllMocks());

describe("Ready to merge on the epic page", () => {
  it("lists every open pull request across the epic's repos with CI, verdicts and what it waits on", async () => {
    const p = setup();
    await p.findByRole("region", { name: "Ready to merge" });
    const prs = await rows(p);
    expect(within(prs[0]).getByRole("link", { name: "acme/api #11" })).toHaveAttribute("href", "https://github.com/acme/api/pull/11");
    expect(prs[0]).toHaveTextContent("Invoices API");
    expect(prs[0]).toHaveTextContent("CI passed");
    expect(prs[0]).toHaveTextContent("QA passed");
    expect(prs[0]).toHaveTextContent("Review passed");
    expect(prs[0]).toHaveTextContent("GitHub: mergeable");
    expect(prs[0]).toHaveTextContent("Should fix: api.go:3: name the error");
    expect(within(prs[1]).getByRole("link", { name: "acme/web #7" })).toBeInTheDocument();
    expect(prs[2]).toHaveTextContent("Waits on: CI failed: test");
    expect(prs[2]).toHaveTextContent("afm is doing: fix round 1: the builder fixes the failing checks");
  });

  it("says which pull requests wait for CI on the new base, and why", async () => {
    const waiting = pr({ ticket: "ORBIT-4", pr: 13, title: "Cards", ready: false, order: 1,
      waits: ["CI on the new base: its CI ran before main moved on by 1 commit"],
      doing: "base update: afm asked GitHub to merge main into it since ORBIT-1 #11 merged as abc; CI runs again on the new head" });
    const p = setup({ epicMerges: async () => ({ ...merges, ready: 0, prs: [waiting] }) });
    const list = await p.findByRole("list", { name: "Pull requests" });
    expect(list).toHaveTextContent("Waits on: CI on the new base: its CI ran before main moved on by 1 commit");
    expect(list).toHaveTextContent("afm is doing: base update: afm asked GitHub to merge main into it since ORBIT-1 #11 merged as abc");
  });

  it("shows the merge line in order with each pull request's turn", async () => {
    const line = [
      pr({ ready: false, waits: ["approval on GitHub"], line: "next in line" }),
      pr({ ticket: "ORBIT-2", pr: 12, ready: false, waits: ["waits its turn to merge (1 ahead)"], line: "waits its turn to merge (1 ahead)", order: 2 }),
      pr({ ticket: "ORBIT-3", pr: 13, ready: false, waits: ["waits its turn to merge (2 ahead)"], line: "waits its turn to merge (2 ahead)", order: 3 }),
    ];
    const p = setup({ epicMerges: async () => ({ ...merges, ready: 0, prs: line }) });
    const prs = await rows(p);
    expect(prs[0]).toHaveTextContent("Merge line: next in line");
    expect(prs[1]).toHaveTextContent("Merge line: waits its turn to merge (1 ahead)");
    expect(prs[2]).toHaveTextContent("Merge line: waits its turn to merge (2 ahead)");
  });

  it("shows who stepped out of the merge line, with why", async () => {
    const line = [
      pr({ ready: false, waits: ["approval on GitHub"], line: "next in line" }),
      pr({ ticket: "ORBIT-2", pr: 12, ready: false, line: "waits on ORBIT-0, which stepped out of the merge line (held): it builds on ORBIT-0", order: 2 }),
      pr({ ticket: "ORBIT-3", pr: 13, ready: false, line: "waits its turn to merge (1 ahead)", order: 3 }),
    ];
    const steppedOut = [
      { ticket: "ORBIT-0", repo: "acme/api", pr: 9, why: "held: waits for its blocker XY-4169" },
      { ticket: "ORBIT-5", repo: "acme/api", why: "queued: waits for a free builder" },
    ];
    const p = setup({ epicMerges: async () => ({ ...merges, ready: 0, prs: line, stepped_out: steppedOut }) });
    const out = await p.findByRole("list", { name: "Stepped out of the merge line" });
    expect(out).toHaveTextContent("ORBIT-0 #9: held: waits for its blocker XY-4169");
    expect(out).toHaveTextContent("ORBIT-5: queued: waits for a free builder");
    expect((await rows(p))[1]).toHaveTextContent("Merge line: waits on ORBIT-0, which stepped out of the merge line (held): it builds on ORBIT-0");
  });

  it("shows no merge line where pull requests merge in any order", async () => {
    const p = setup();
    await rows(p);
    expect(p.queryByText(/Merge line:/)).not.toBeInTheDocument();
  });

  it("says merging into a repo stopped while its base is red, naming the merge", async () => {
    const why = "acme/api: main is red: CI failed on 00a33b1 (test) after afm merged ORBIT-1 #11 as abc; afm merges nothing into main until it is green";
    const p = setup({ epicMerges: async () => ({ ...merges, ready: 0, prs: [], stopped: [why] }) });
    expect(await p.findByRole("alert", { name: "Merging stopped" })).toHaveTextContent(`Merging stopped: ${why}`);
  });

  it("marks a pull request that fixes red main and offers it to merge while main is red", async () => {
    const red = "acme/api: main is red: CI failed on 00a33b1 (test); until it is green, afm merges into main only a pull request whose CI passed on its red tip";
    const fix = pr({ ticket: "ORBIT-5", pr: 14, title: "Fix the build", fixes_red: true, order: 1 });
    const held = pr({ ticket: "ORBIT-6", pr: 15, title: "Cards", ready: false, order: 2, waits: [red.slice("acme/api: ".length)] });
    const p = setup({ epicMerges: async () => ({ ...merges, ready: 1, prs: [fix, held], stopped: [red] }) });
    const list = await p.findByRole("list", { name: "Pull requests" });
    const [first, second] = within(list).getAllByRole("listitem").filter((li) => li.parentElement === list);
    if (!first || !second) throw new Error("want two pull requests listed");
    expect(within(first).getByText("Fixes red main")).toHaveAttribute("title", "Its CI passed where main fails, so it may merge while main is red");
    expect(within(first).getByRole("button", { name: "Merge ORBIT-5" })).toBeInTheDocument();
    expect(within(second).queryByText("Fixes red main")).toBeNull();
    expect(within(second).queryByRole("button", { name: "Merge ORBIT-6" })).toBeNull();
  });

  it("says main is red since the merge and names its fix ticket, until it is green", async () => {
    const red = "acme/api: main is red: CI failed on 00a33b1 (test) after afm merged ORBIT-1 #11 as abc; afm merges nothing into main until it is green";
    const fix = "acme/api: main is red since ORBIT-1 #11 as abc, fix: ORBIT-9";
    const p = setup({ epicMerges: async () => ({ ...merges, ready: 0, prs: [], stopped: [red], repairs: [fix] }) });
    expect(await p.findByRole("status", { name: "Repair" })).toHaveTextContent(fix);
  });

  it("offers Merge only on a ready pull request", async () => {
    const p = setup();
    const prs = await rows(p);
    expect(within(prs[0]).getByRole("button", { name: "Merge ORBIT-1" })).toBeInTheDocument();
    expect(within(prs[1]).getByRole("button", { name: "Merge ORBIT-2" })).toBeInTheDocument();
    expect(within(prs[2]).queryByRole("button", { name: /Merge/ })).not.toBeInTheDocument();
  });

  it("asks to confirm with the repo, pull request and title before merging, and merges nothing on cancel", async () => {
    const user = userEvent.setup();
    const mergeEpicPR = vi.fn(async () => ({ ticket: "ORBIT-1", run_id: 4, pr: 11, commit: "abc", url: "u" }));
    const p = setup({ mergeEpicPR });
    await user.click(await p.findByRole("button", { name: "Merge ORBIT-1" }));
    const ask = p.getByRole("alertdialog");
    expect(ask).toHaveTextContent('acme/api #11 "Invoices API"');
    await user.click(within(ask).getByRole("button", { name: "Cancel" }));
    expect(mergeEpicPR).not.toHaveBeenCalled();

    await user.click(p.getByRole("button", { name: "Merge ORBIT-1" }));
    await user.click(within(p.getByRole("alertdialog")).getByRole("button", { name: "Merge #11" }));
    expect(mergeEpicPR).toHaveBeenCalledWith("ORBIT", "ORBIT-1");
    expect(await p.findByRole("status", { name: "Merge result" })).toHaveTextContent("Merged ORBIT-1 as abc");
  });

  it("merges all ready ones in build order after one confirm listing them, and says where it stopped", async () => {
    const user = userEvent.setup();
    const mergeEpicReady = vi.fn(async () => ({
      epic: "ORBIT", merged: [{ ticket: "ORBIT-1", run_id: 4, pr: 11, commit: "abc", url: "u" }], failed: "ORBIT-2",
      reason: "conflict: GitHub refused", left: [],
    }));
    const p = setup({ mergeEpicReady });
    await user.click(await p.findByRole("button", { name: "Merge all ready (2)" }));
    const ask = p.getByRole("alertdialog");
    expect(within(ask).getAllByRole("listitem").map((li) => li.textContent)).toEqual([
      'acme/api #11 "Invoices API" (ORBIT-1)',
      'acme/web #7 "Invoice page" (ORBIT-2)',
    ]);
    expect(mergeEpicReady).not.toHaveBeenCalled();
    await user.click(within(ask).getByRole("button", { name: "Merge 2 pull requests" }));
    expect(mergeEpicReady).toHaveBeenCalledWith("ORBIT", ["ORBIT-1", "ORBIT-2"]);
    expect(await p.findByRole("alert")).toHaveTextContent("Stopped at ORBIT-2: conflict: GitHub refused");
    expect(p.getByRole("status", { name: "Merge result" })).toHaveTextContent("Merged ORBIT-1 as abc");
  });

  it("sends any open pull request back to its builder with a note, in its own run", async () => {
    const user = userEvent.setup();
    const rework = vi.fn(async (key: string, _run: number | "latest", o: { note: string }) => ({
      ticket: key, run_id: 4, pr: 12, by: "afm ui", note: o.note, round: 2, rounds: 2,
    }));
    const p = setup({ rework });
    const prs = await rows(p);
    await user.click(within(prs[2]).getByRole("button", { name: "Send ORBIT-3 back to builder" }));
    await user.type(within(prs[2]).getByRole("textbox", { name: "Note for the builder" }), "keep the old refund path");
    expect(rework).not.toHaveBeenCalled();
    await user.click(within(prs[2]).getByRole("button", { name: "Send back" }));
    expect(rework).toHaveBeenCalledWith("ORBIT-3", 4, { note: "keep the old refund path" });
    expect(await within(prs[2]).findByRole("status")).toHaveTextContent("Sent back: pull request #12 gets round 2 of 2");
  });

  it("counts ready pull requests in what needs me", async () => {
    const p = setup();
    await p.findByRole("region", { name: "Ready to merge" });
    expect(await p.findByRole("status", { name: "Needs me" })).toHaveTextContent("Needs me: 5");
  });

  it("shows nothing when the server cannot merge", async () => {
    const p = setup({ epicMerges: async () => Promise.reject(new ApiError(404, "this server cannot merge pull requests")) });
    await p.findByRole("list", { name: "Stages" });
    expect(p.queryByRole("region", { name: "Ready to merge" })).not.toBeInTheDocument();
    expect(p.getByRole("status", { name: "Needs me" })).toHaveTextContent("Needs me: 3");
  });
});
