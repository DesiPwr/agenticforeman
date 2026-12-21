import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import type { WorkerMachine } from "@/api/setup";
import type { FeedAction, FeedActRequest, FeedItem } from "@/api/types";
import { fakeClient } from "@/test/client";

// A machine asking to join, as GET /feed and GET /workers/{name} answer.
const joinItem: FeedItem = {
  id: "machine_join:box",
  server: "",
  kind: "machine_join",
  machine: "box",
  title: "Machine box (bob) asks to join",
  why: "afm proposes 2 slots, servers main, repos acme/a, acme/b",
  unblocks: 0,
  details: "afm proposes 2 slots.\n- left out server gone: not a server on this conductor",
  typed: false,
  options: [
    { id: "approve", label: "Approve", recommended: true, text: "", undo: false },
    { id: "adjust", label: "Adjust and approve", text: "required", undo: false },
    { id: "decline", label: "Decline", text: "optional", undo: false },
  ],
};

const box: WorkerMachine = {
  name: "box",
  owner: "bob",
  fingerprint: "SHA256:box",
  state: "asked",
  servers: [],
  servers_offered: ["main", "gone"],
  server_choices: ["main", "gone"],
  slots_offered: 2,
  slots_allowed: 0,
  repos_offered: ["acme/a", "acme/b"],
  repos_allowed: [],
  hours_offered: "",
  hours_allowed: "",
  afm_version: "v1",
  created_at: "2026-12-14T09:00:00Z",
  checks: [{ name: "Docker", ok: true, detail: "running" }],
  recommendation: { servers: ["main"], slots: 2, repos: ["acme/a", "acme/b"], reasons: [], left_out: [] },
  history: [],
};

const done: FeedAction = { id: "a1", server: "", item: "machine_join:box", option: "approve", state: "done", result: "approved" };

async function openJoin() {
  const user = userEvent.setup();
  const feedAct = vi.fn<(req: FeedActRequest) => Promise<FeedAction>>(async () => done);
  let items = [joinItem];
  const client = fakeClient({
    feed: async () => ({ items, merging: [], resolved: [], undo_seconds: 10 }),
    feedAct: vi.fn(async (req) => {
      items = [];
      return feedAct(req);
    }),
    worker: vi.fn(async () => box),
  });
  window.location.hash = "";
  render(<App client={client} events={() => () => {}} />);
  const list = await screen.findByRole("list", { name: "Waiting on you" });
  await user.click(within(list).getByRole("button", { name: /^Machine box/ }));
  const region = screen.getByRole("region", { name: /^Details: Machine box/ });
  await within(region).findByRole("checkbox", { name: "acme/b" });
  return { user, region, feedAct };
}

describe("a machine asking to join in Needs you", () => {
  it("shows the recommendation, what it left out, and approves it in one click", async () => {
    const { user, region, feedAct } = await openJoin();
    expect(region).toHaveTextContent("left out server gone: not a server on this conductor");
    expect(within(region).getByRole("checkbox", { name: "main" })).toBeChecked();
    expect(within(region).getByRole("checkbox", { name: "gone" })).not.toBeChecked();
    await user.click(within(region).getByRole("button", { name: "Approve, recommended" }));
    expect(feedAct).toHaveBeenCalledWith({ server: "", item: "machine_join:box", option: "approve" });
  });

  it("approves it with a repo taken out, and offers nothing it did not offer", async () => {
    const { user, region, feedAct } = await openJoin();
    expect(within(region).queryByRole("checkbox", { name: "acme/z" })).not.toBeInTheDocument();
    expect(within(region).getByRole("spinbutton", { name: /Slots/ })).toHaveAttribute("max", "2");
    await user.click(within(region).getByRole("checkbox", { name: "acme/b" }));
    await user.click(within(region).getByRole("button", { name: "Approve, recommended" }));
    expect(feedAct).toHaveBeenCalledWith({
      server: "",
      item: "machine_join:box",
      option: "adjust",
      text: JSON.stringify({ servers: ["main"], repos: ["acme/a"], slots: 2 }),
    });
  });

  it("declines it with the typed reason", async () => {
    const { user, region, feedAct } = await openJoin();
    await user.type(within(region).getByRole("textbox", { name: /Why, if you decline/ }), "not ours");
    await user.click(within(region).getByRole("button", { name: "Decline" }));
    expect(feedAct).toHaveBeenCalledWith({ server: "", item: "machine_join:box", option: "decline", text: "not ours" });
  });
});
