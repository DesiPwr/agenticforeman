import { describe, expect, it, vi } from "vitest";
import { ApiError, createClient, readCsrf } from "./client";

function answer(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

describe("createClient", () => {
  it("reads the calls the shell uses, with the browser's cookie", async () => {
    const fetch = vi.fn(async (url: string) => {
      switch (url) {
        case "/server":
          return answer(200, { name: "studio", version: "v0.1.30", ui: true });
        case "/inbox?run=latest":
          return answer(200, [{ kind: "merge", subject: "DEV-1", text: "ready" }]);
        case "/resources?run=latest":
          return answer(200, { run_id: 4, plan: { current: 0.2, weekly: 0.78, windows: [] } });
        case "/runs/latest":
          return answer(200, { run: { id: 4 }, tickets: [], text: "" });
      }
      return answer(404, { error: "no such call" });
    });
    const api = createClient({ fetch, csrf: "c" });
    expect(await api.server()).toEqual({ name: "studio", version: "v0.1.30", ui: true });
    expect(await api.inbox()).toHaveLength(1);
    expect((await api.resources()).plan?.weekly).toBe(0.78);
    expect((await api.runStatus()).run.id).toBe(4);
    for (const [, init] of fetch.mock.calls as unknown as [string, RequestInit][]) {
      expect(init.credentials).toBe("same-origin");
      expect(init.method).toBe("GET");
    }
  });

  it("sends the page's header on a call that changes something", async () => {
    const fetch = vi.fn(async () => answer(200, { id: 7, state: "stopping" }));
    const api = createClient({ fetch, csrf: "the-page-value" });
    await api.stopRun(7);
    const [url, init] = fetch.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/runs/7/stop");
    expect(init.method).toBe("POST");
    expect(new Headers(init.headers).get("X-AFM-CSRF")).toBe("the-page-value");
  });

  it("reads the operator feed and acts on its items, undoing on the server that holds them", async () => {
    const fetch = vi.fn(async () => answer(200, { items: [], merging: [], resolved: [], undo_seconds: 10 }));
    const api = createClient({ fetch, csrf: "c" });
    expect((await api.feed()).undo_seconds).toBe(10);
    await api.feedAct({ server: "team", item: "plan:4", option: "reject", text: "wrong epic" });
    await api.feedUndo("team", "a7");
    const calls = fetch.mock.calls as unknown as [string, RequestInit][];
    expect(calls.map(([url, init]) => `${init.method} ${url} ${String(init.body ?? "")}`)).toEqual([
      "GET /feed ",
      'POST /feed/act {"server":"team","item":"plan:4","option":"reject","text":"wrong epic"}',
      'POST /feed/undo {"server":"team","action":"a7"}',
    ]);
  });

  it("reads and flips the Setup screen's switches, connections, repo reads and capacity", async () => {
    const fetch = vi.fn(async () => answer(200, []));
    const api = createClient({ fetch, csrf: "c" });
    await api.switches();
    await api.setSwitch("merge_ready", true);
    await api.connections(true);
    await api.connections();
    await api.inspectRepo("acme/gadgets");
    await api.capacity();
    const calls = fetch.mock.calls as unknown as [string, RequestInit][];
    expect(calls.map(([url, init]) => `${init.method} ${url} ${String(init.body ?? "")}`)).toEqual([
      "GET /switches ",
      'PUT /switches/merge_ready {"on":true}',
      "GET /connections?fresh=1 ",
      "GET /connections ",
      'POST /repos/inspect {"address":"acme/gadgets"}',
      "GET /capacity ",
    ]);
  });

  it("reads the Work screen, and calls another server through /servers/<name>", async () => {
    const fetch = vi.fn(async () => answer(200, { servers: [], runs: [], tickets: [], agents: [], activity: [], epics: [] }));
    const api = createClient({ fetch, csrf: "c" });
    await api.work();
    const team = api.on("team");
    await team.ticket("DEV-4", 7);
    await team.stopRun(7);
    expect(api.on("")).toBe(api);
    const calls = fetch.mock.calls as unknown as [string, RequestInit][];
    expect(calls.map(([url, init]) => `${init.method} ${url}`)).toEqual([
      "GET /work",
      "GET /servers/team/tickets/DEV-4?run=7",
      "POST /servers/team/runs/7/stop",
    ]);
    expect(new Headers(calls[2]?.[1].headers).get("X-AFM-CSRF")).toBe("c");
  });

  it("continues a stopped run", async () => {
    const fetch = vi.fn(async () => answer(200, { id: 6, state: "running" }));
    const api = createClient({ fetch, csrf: "c" });
    expect((await api.continueRun(6)).state).toBe("running");
    const [url, init] = fetch.mock.calls[0] as unknown as [string, RequestInit];
    expect(`${init.method} ${url}`).toBe("POST /runs/6/continue");
  });

  it("calls the ticket page's routes", async () => {
    const fetch = vi.fn(async () => answer(200, {}));
    const api = createClient({ fetch, csrf: "c" });
    await api.ticket("DEV-12", 4);
    await api.ticketTracker("DEV-12");
    await api.ticketAgents("DEV-12", 4);
    await api.agentOutput("s 1", 9);
    await api.runResources(4);
    expect(fetch.mock.calls.map((c) => (c as unknown as [string])[0])).toEqual([
      "/tickets/DEV-12?run=4",
      "/tickets/DEV-12/tracker?run=latest",
      "/tickets/DEV-12/agents?run=4",
      "/agents/s%201/output?after=9&limit=1000",
      "/runs/4/resources",
    ]);
  });

  it("sends a message to an agent as JSON, with the page's header", async () => {
    const fetch = vi.fn(async () => answer(200, { id: 3, from: "operator", to: "builder-DEV-12", body: "hi", sent: "" }));
    const api = createClient({ fetch, csrf: "v" });
    await api.say("builder-DEV-12", "use the helper", 4);
    const [url, init] = fetch.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/agents/builder-DEV-12/messages?run=4");
    expect(init.method).toBe("POST");
    expect(JSON.parse(String(init.body))).toEqual({ body: "use the helper" });
    expect(new Headers(init.headers).get("X-AFM-CSRF")).toBe("v");
    expect(new Headers(init.headers).get("Content-Type")).toBe("application/json");
  });

  it("reads, approves and rejects a run's plan, and merges a ticket, with the page's header", async () => {
    const fetch = vi.fn(async () => answer(200, {}));
    const api = createClient({ fetch, csrf: "v" });
    await api.runPlan(5);
    await api.approvePlan(5);
    await api.rejectPlan(5, "split DEV-9");
    await api.dismissPlan(5);
    await api.merge("DEV 9", 4);
    const calls = fetch.mock.calls as unknown as [string, RequestInit][];
    expect(calls.map(([url, init]) => `${init.method} ${url}`)).toEqual([
      "GET /runs/5/plan",
      "POST /runs/5/plan/approve",
      "POST /runs/5/plan/reject",
      "POST /runs/5/plan/dismiss",
      "POST /tickets/DEV%209/merge?run=4",
    ]);
    expect(JSON.parse(String(calls[2]?.[1].body))).toEqual({ reason: "split DEV-9" });
    for (const [, init] of calls.slice(1)) expect(new Headers(init.headers).get("X-AFM-CSRF")).toBe("v");
  });

  it("sends an open pull request back to its builder with the note", async () => {
    const fetch = vi.fn(async () => answer(200, {}));
    const api = createClient({ fetch, csrf: "v" });
    await api.rework("DEV 9", "latest", { note: "rename it" });
    const [url, init] = (fetch.mock.calls as unknown as [string, RequestInit][])[0] ?? [];
    expect(`${init?.method} ${url}`).toBe("POST /tickets/DEV%209/rework?run=latest");
    expect(JSON.parse(String(init?.body))).toEqual({ note: "rename it" });
    expect(new Headers(init?.headers).get("X-AFM-CSRF")).toBe("v");
  });

  it("resumes a held ticket with its note, with the page's header", async () => {
    const fetch = vi.fn(async () => answer(200, {}));
    const api = createClient({ fetch, csrf: "v" });
    await api.resume("DEV 9", 4, { note: "go on", confirm: true });
    const [url, init] = (fetch.mock.calls as unknown as [string, RequestInit][])[0] ?? [];
    expect(`${init?.method} ${url}`).toBe("POST /tickets/DEV%209/resume?run=4");
    expect(JSON.parse(String(init?.body))).toEqual({ note: "go on", confirm: true });
    expect(new Headers(init?.headers).get("X-AFM-CSRF")).toBe("v");
  });

  it("reads a run's architect decisions", async () => {
    const fetch = vi.fn(async () => answer(200, []));
    const api = createClient({ fetch, csrf: "v" });
    await api.decisions(5);
    await api.decisions("latest");
    const calls = fetch.mock.calls as unknown as [string, RequestInit][];
    expect(calls.map(([url, init]) => `${init.method} ${url}`)).toEqual(["GET /runs/5/decisions", "GET /runs/latest/decisions"]);
  });

  it("reads and answers decisions put to a person", async () => {
    const fetch = vi.fn(async () => answer(200, []));
    const api = createClient({ fetch, csrf: "v" });
    await api.openDecisions();
    await api.decision(7);
    await api.ticketDecisions("DEV-138");
    await api.answerDecision(7, { option: "1", note: "ship v3" });
    const calls = fetch.mock.calls as unknown as [string, RequestInit][];
    expect(calls.map(([url, init]) => `${init.method} ${url}`)).toEqual([
      "GET /decisions/open",
      "GET /decisions/7",
      "GET /tickets/DEV-138/decisions",
      "POST /decisions/7/answer",
    ]);
    expect(calls[3]?.[1].body).toBe(JSON.stringify({ option: "1", note: "ship v3" }));
    expect(new Headers(calls[3]?.[1].headers).get("X-AFM-CSRF")).toBe("v");
  });

  it("asks a decision in the tracker", async () => {
    const fetch = vi.fn(async () => answer(200, {}));
    const api = createClient({ fetch, csrf: "v" });
    await api.askDecision(7);
    await api.askDecision(8, "Net or gross?");
    const calls = fetch.mock.calls as unknown as [string, RequestInit][];
    expect(calls.map(([url, init]) => `${init.method} ${url}`)).toEqual(["POST /decisions/7/ask", "POST /decisions/8/ask"]);
    expect(new Headers(calls[0]?.[1].headers).get("X-AFM-CSRF")).toBe("v");
    expect(calls[1]?.[1].body).toBe(JSON.stringify({ title: "Net or gross?" }));
  });

  it("reads the calls the run board uses", async () => {
    const fetch = vi.fn(async (url: string) => {
      switch (url) {
        case "/runs":
          return answer(200, [{ run: { id: 4 }, tickets: 2, merged: 1 }]);
        case "/runs/4/report":
          return answer(200, { run: { id: 4 }, lines: [] });
        case "/projects":
          return answer(200, [{ name: "acme", options: {} }]);
      }
      return answer(404, { error: "no such call" });
    });
    const api = createClient({ fetch, csrf: "c" });
    expect((await api.runs())[0]?.merged).toBe(1);
    expect((await api.report(4)).run.id).toBe(4);
    expect((await api.projects())[0]?.name).toBe("acme");
  });

  it("reads a page of a run's log, with only the filters given", async () => {
    const fetch = vi.fn(async () => answer(200, { run_id: 4, lines: [], next: 0, more: false }));
    const api = createClient({ fetch, csrf: "c" });
    await api.runLog(4);
    await api.runLog("latest", { after: 12, level: "WARN", ticket: "DEV 9" });
    await api.runLog(4, { level: "", ticket: "" });
    expect((fetch.mock.calls as unknown as [string][]).map(([url]) => url)).toEqual([
      "/runs/4/log?limit=100",
      "/runs/latest/log?limit=100&after=12&level=WARN&ticket=DEV+9",
      "/runs/4/log?limit=100",
    ]);
  });

  it("starts a run with only the options given, and the page's header", async () => {
    const fetch = vi.fn(async () => answer(200, { id: 9, state: "running" }));
    const api = createClient({ fetch, csrf: "v" });
    expect((await api.startRun({ ProjectName: "acme", Base: "main" })).id).toBe(9);
    const [url, init] = fetch.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/runs");
    expect(init.method).toBe("POST");
    expect(JSON.parse(init.body as string)).toEqual({ ProjectName: "acme", Base: "main" });
    expect(new Headers(init.headers).get("X-AFM-CSRF")).toBe("v");
    expect(new Headers(init.headers).get("Content-Type")).toBe("application/json");
  });

  it("turns a refusal into an error with the server's message", async () => {
    const api = createClient({ fetch: async () => answer(401, { error: "a valid token is required" }), csrf: "" });
    const err = await api.server().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).status).toBe(401);
    expect((err as ApiError).message).toBe("a valid token is required");
  });

  it("keeps the field a refusal names and why", async () => {
    const body = { error: "max_agents must be at least 4", field: "max_agents", reason: "must be at least 4" };
    const api = createClient({ fetch: async () => answer(400, body), csrf: "" });
    await expect(api.setProjectSettings("afm", "ann", { max_agents: 2 })).rejects.toMatchObject({
      status: 400,
      field: "max_agents",
      reason: "must be at least 4",
    });
  });

  it("calls the project routes, sending who changes what", async () => {
    const fetch = vi.fn(async () => answer(200, {}));
    const api = createClient({ fetch, csrf: "c" });
    await api.project("my app");
    await api.createProject({ name: "web", pack: "", options: { Repo: "/web", GitHubRepo: "o/web", Base: "main", Checks: [] } });
    await api.updateProject("web", "ann", { base: "develop" });
    await api.projectSettings("web");
    await api.setProjectSettings("web", "ann", { poll: "30s" });
    await api.projectHistory("web");
    const calls = (fetch.mock.calls as unknown as [string, RequestInit][]).map(([url, init]) => [init.method, url, init.body]);
    expect(calls).toEqual([
      ["GET", "/projects/my%20app", undefined],
      ["POST", "/projects", JSON.stringify({ name: "web", pack: "", options: { Repo: "/web", GitHubRepo: "o/web", Base: "main", Checks: [] } })],
      ["PUT", "/projects/web", JSON.stringify({ by: "ann", base: "develop" })],
      ["GET", "/projects/web/settings", undefined],
      ["PUT", "/projects/web/settings", JSON.stringify({ by: "ann", poll: "30s" })],
      ["GET", "/projects/web/history", undefined],
    ]);
  });

  it("names the status when the answer is not JSON", async () => {
    const api = createClient({ fetch: async () => new Response("boom", { status: 502 }), csrf: "" });
    await expect(api.server()).rejects.toMatchObject({ status: 502, message: "HTTP 502" });
  });
});

describe("tryStack", () => {
  // stream answers with the events as one event stream, split mid-line so
  // the reader must join chunks.
  function stream(events: string[]): Response {
    const text = events.map((e) => `${e}\n\n`).join(": keep-alive\n\n");
    const half = Math.floor(text.length / 2);
    const body = new ReadableStream<Uint8Array>({
      start(c) {
        c.enqueue(new TextEncoder().encode(text.slice(0, half)));
        c.enqueue(new TextEncoder().encode(text.slice(half)));
        c.close();
      },
    });
    return new Response(body, { status: 200, headers: { "Content-Type": "text/event-stream" } });
  }

  it("posts the project with the page's header and follows each step to the result", async () => {
    const fetch = vi.fn(async () =>
      stream([
        'event: step\ndata: {"step":{"name":"stack up","status":"running"}}',
        'event: step\ndata: {"step":{"name":"stack up","status":"passed","took":1200000000}}',
        'event: done\ndata: {"result":{"passed":true,"dir":"/wt/try-1","branch":"afm/try-1","steps":[],"peak_memory":536870912}}',
      ]),
    );
    const api = createClient({ fetch, csrf: "c" });
    const steps: string[] = [];
    const res = await api.tryStack("acme", (s) => steps.push(`${s.name} ${s.status}`));
    expect(res).toMatchObject({ passed: true, peak_memory: 536870912 });
    expect(steps).toEqual(["stack up running", "stack up passed"]);
    const [url, init] = fetch.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/stacks/try");
    expect(init.method).toBe("POST");
    expect(init.body).toBe(JSON.stringify({ project: "acme" }));
    expect(new Headers(init.headers).get("X-AFM-CSRF")).toBe("c");
  });

  it("turns a try that could not run into an error", async () => {
    const api = createClient({ fetch: async () => stream(['event: done\ndata: {"error":"docker is not running"}']), csrf: "" });
    await expect(api.tryStack("acme", () => {})).rejects.toThrow("docker is not running");
    const refused = createClient({ fetch: async () => answer(400, { error: "no stack to try" }), csrf: "" });
    await expect(refused.tryStack("acme", () => {})).rejects.toMatchObject({ status: 400, message: "no stack to try" });
  });
});

describe("setup", () => {
  it("follows the setup's stream, telling each report as a row's check ends", async () => {
    const text =
      'event: progress\ndata: {"progress":{"server":"","pack":"","items":[{"name":"git","state":"checking"}]}}\n\n' +
      'event: done\ndata: {"report":{"server":"","pack":"","items":[{"name":"git","state":"done"}]}}\n\n';
    const fetch = vi.fn(async () => new Response(text, { status: 200, headers: { "Content-Type": "text/event-stream" } }));
    const api = createClient({ fetch, csrf: "c" });
    const seen: string[] = [];
    const r = await api.setup((p) => seen.push(p.items.map((i) => i.state).join()));
    expect(seen).toEqual(["checking"]);
    expect(r.items).toEqual([{ name: "git", state: "done" }]);
    const [url, init] = fetch.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/setup/stream");
    expect(init.method).toBe("GET");

    const failing = createClient({ fetch: async () => new Response('event: done\ndata: {"error":"pack gone"}\n\n'), csrf: "" });
    await expect(failing.setup()).rejects.toThrow("pack gone");
  });
});

describe("intake calls", () => {
  it("calls the intake routes, with the page's header on each change", async () => {
    const fetch = vi.fn(async () => answer(200, {}));
    const api = createClient({ fetch, csrf: "c" });
    await api.intakes();
    await api.intakeStatus(3);
    await api.intakeLedger(3);
    await api.intakeDrafts(3);
    await api.intakeClauses(3);
    await api.startIntake({ name: "prd-billing", epic: "DEV-10", format: "markdown", text: "# 1" });
    await api.draftIntake(3, { repo: "web" });
    await api.editDraft(3, "d 1", { title: "Totals", criteria: ["shows totals"] });
    await api.dropDraft(3, "d1");
    await api.approveDraft(3, "d1");
    await api.approveIntake(3);
    const calls = fetch.mock.calls as unknown as [string, RequestInit][];
    expect(calls.map(([url, init]) => `${init.method} ${url}`)).toEqual([
      "GET /intake",
      "GET /intake/3/status",
      "GET /intake/3/ledger",
      "GET /intake/3/drafts",
      "GET /intake/3/clauses",
      "POST /intake",
      "POST /intake/3/draft",
      "PUT /intake/3/drafts/d%201",
      "POST /intake/3/drafts/d1/drop",
      "POST /intake/3/drafts/d1/approve",
      "POST /intake/3/approve",
    ]);
    expect(JSON.parse(String(calls[5]?.[1].body))).toEqual({ name: "prd-billing", epic: "DEV-10", format: "markdown", text: "# 1" });
    expect(JSON.parse(String(calls[6]?.[1].body))).toEqual({ repo: "web" });
    expect(JSON.parse(String(calls[7]?.[1].body))).toEqual({ title: "Totals", criteria: ["shows totals"] });
    for (const [, init] of calls.slice(5)) expect(new Headers(init.headers).get("X-AFM-CSRF")).toBe("c");
  });
});

describe("follow calls", () => {
  it("follows a document and lists those followed, with the page's header on the change", async () => {
    const fetch = vi.fn(async () => answer(200, {}));
    const api = createClient({ fetch, csrf: "c" });
    await api.follow({ path: "/p/lookup.md", epic: "DEV-1", repo: "/r", name: "lookup" });
    await api.following();
    const calls = fetch.mock.calls as unknown as [string, RequestInit][];
    expect(calls.map(([url, init]) => `${init.method} ${url}`)).toEqual(["POST /intake/follow", "GET /intake/following"]);
    expect(JSON.parse(String(calls[0]?.[1].body))).toEqual({ path: "/p/lookup.md", epic: "DEV-1", repo: "/r", name: "lookup" });
    expect(new Headers(calls[0]?.[1].headers).get("X-AFM-CSRF")).toBe("c");
  });
});

describe("readCsrf", () => {
  it("reads the value the server wrote", () => {
    document.head.innerHTML = '<meta name="afm-csrf" content="abc">';
    expect(readCsrf(document)).toBe("abc");
  });

  it("is empty when the server wrote none", () => {
    document.head.innerHTML = '<meta name="afm-csrf" content="__AFM_CSRF__">';
    expect(readCsrf(document)).toBe("");
    document.head.innerHTML = "";
    expect(readCsrf(document)).toBe("");
  });
});
