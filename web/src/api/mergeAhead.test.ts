import { describe, expect, it, vi } from "vitest";
import { mergeAhead } from "./mergeAhead";

const merged = { ticket: "DEV-28", run_id: 4, pr: 8, commit: "c8", url: "https://github.com/acme/widgets/pull/8" };

describe("mergeAhead", () => {
  it("posts the ticket's merge with why it goes ahead of its order, signed with the page's token", async () => {
    const fetch = vi.fn(async () => new Response(JSON.stringify(merged), { status: 200 }));
    expect(await mergeAhead("DEV-28", 4, "DEV-27 needs it first", { fetch, csrf: "tok" })).toEqual(merged);
    expect(fetch).toHaveBeenCalledWith("/tickets/DEV-28/merge?run=4", {
      method: "POST",
      credentials: "same-origin",
      headers: { Accept: "application/json", "Content-Type": "application/json", "X-AFM-CSRF": "tok" },
      // afm refuses a merge ahead of order that does not say who merges it.
      body: JSON.stringify({ ahead_of_order: "DEV-27 needs it first", by: "afm ui" }),
    });
  });

  it("says why the server refused it", async () => {
    const fetch = vi.fn(async () => new Response(JSON.stringify({ error: "not approved" }), { status: 409 }));
    await expect(mergeAhead("DEV-28", 4, "why", { fetch, csrf: "" })).rejects.toThrow("not approved");
  });
});
