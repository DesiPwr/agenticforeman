import { describe, expect, it, vi } from "vitest";
import { startWork } from "./startWork";

describe("startWork", () => {
  it("posts the work to POST /start, signed with the page's token, and answers the server afm picked", async () => {
    const answer = { server: "team", result: "Planned DEV-7: the plan waits on you here." };
    const fetch = vi.fn(async () => new Response(JSON.stringify(answer), { status: 200 }));
    expect(await startWork({ tickets: ["DEV-7"] }, { fetch, csrf: "tok" })).toEqual(answer);
    expect(fetch).toHaveBeenCalledWith("/start", {
      method: "POST",
      credentials: "same-origin",
      headers: { Accept: "application/json", "Content-Type": "application/json", "X-AFM-CSRF": "tok" },
      body: JSON.stringify({ tickets: ["DEV-7"] }),
    });
  });

  it("says why the server refused it", async () => {
    const fetch = vi.fn(async () => new Response(JSON.stringify({ error: "name the epic the document is for" }), { status: 400 }));
    await expect(startWork({ path: "/docs/prd.md" }, { fetch, csrf: "" })).rejects.toThrow("name the epic the document is for");
  });
});
