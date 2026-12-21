import { describe, expect, it, vi } from "vitest";
import { subscribeEvents, type StreamState } from "./events";
import type { AfmEvent } from "./types";

function event(id: number, kind = "ticket_started"): AfmEvent {
  return { id, run_id: 4, kind, subject: "DEV-1", body: "", at: "2026-11-28T09:00:00Z" };
}

function frame(e: AfmEvent): string {
  return `id: ${e.id}\nevent: ${e.kind}\ndata: ${JSON.stringify(e)}\n\n`;
}

// stream is an event stream that sends frames, then ends as a restarting
// server's would.
function stream(...frames: string[]): Response {
  const enc = new TextEncoder();
  const body = new ReadableStream<Uint8Array>({
    start(c) {
      // A frame split across reads must still be read whole.
      for (const f of frames) {
        const mid = Math.floor(f.length / 2);
        c.enqueue(enc.encode(f.slice(0, mid)));
        c.enqueue(enc.encode(f.slice(mid)));
      }
      c.close();
    },
  });
  return new Response(body, { status: 200, headers: { "Content-Type": "text/event-stream" } });
}

describe("subscribeEvents", () => {
  it("reads events and reconnects after a restart from the last one seen", async () => {
    const urls: string[] = [];
    const answers = [
      () => stream(frame(event(1)), ": keep-alive\n\n", frame(event(2))),
      () => Promise.reject(new TypeError("connection refused")),
      () => stream(frame(event(3))),
    ];
    const seen: number[] = [];
    const states: StreamState[] = [];
    const waits: number[] = [];
    let stop = () => {};
    const done = new Promise<void>((resolve) => {
      stop = subscribeEvents({
        fetch: async (url: string) => {
          urls.push(url);
          const next = answers.shift();
          if (!next) return new Promise<Response>(() => {});
          return next();
        },
        onEvent: (e) => {
          seen.push(e.id);
          if (e.id === 3) resolve();
        },
        onState: (s) => states.push(s),
        wait: async (ms) => {
          waits.push(ms);
        },
        delays: [10, 20],
      });
    });
    await done;
    stop();
    expect(seen).toEqual([1, 2, 3]);
    expect(urls).toEqual(["/events?run=latest&after=0", "/events?run=latest&after=2", "/events?run=latest&after=2"]);
    expect(waits).toEqual([10, 20]);
    expect(states).toEqual(["live", "reconnecting", "reconnecting", "live"]);
  });

  it("stops trying once the browser is signed out", async () => {
    const fetch = vi.fn(async () => new Response("{}", { status: 401 }));
    const states: StreamState[] = [];
    await new Promise<void>((resolve) => {
      subscribeEvents({
        fetch,
        onEvent: () => {},
        onState: (s) => {
          states.push(s);
          if (s === "signed-out") resolve();
        },
        wait: async () => {},
      });
    });
    await new Promise((r) => setTimeout(r, 10));
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(states).toEqual(["signed-out"]);
  });

  it("follows an intake's own stream when given one", async () => {
    const urls: string[] = [];
    await new Promise<void>((resolve) => {
      const stop = subscribeEvents({
        intake: 3,
        fetch: async (url: string) => {
          urls.push(url);
          return urls.length === 1 ? stream(frame({ ...event(5, "agent_text"), run_id: 0, intake_id: 3 })) : new Promise<Response>(() => {});
        },
        onEvent: () => {
          stop();
          resolve();
        },
        wait: async () => {},
      });
    });
    expect(urls).toEqual(["/intake/3/events?after=0"]);
  });

  it("follows Home's change stream when asked for home", async () => {
    const urls: string[] = [];
    await new Promise<void>((resolve) => {
      const stop = subscribeEvents({
        home: true,
        fetch: async (url: string) => {
          urls.push(url);
          return urls.length === 1 ? stream(frame({ ...event(1, "home_changed"), run_id: 0 })) : new Promise<Response>(() => {});
        },
        onEvent: (e) => {
          expect(e.kind).toBe("home_changed");
          stop();
          resolve();
        },
        wait: async () => {},
      });
    });
    expect(urls).toEqual(["/home/events?after=0"]);
  });

  it("follows another server's run stream through /servers/<name>", async () => {
    const urls: string[] = [];
    await new Promise<void>((resolve) => {
      const stop = subscribeEvents({
        server: "team",
        run: 7,
        fetch: async (url: string) => {
          urls.push(url);
          return urls.length === 1 ? stream(frame(event(1))) : new Promise<Response>(() => {});
        },
        onEvent: () => {
          stop();
          resolve();
        },
        wait: async () => {},
      });
    });
    expect(urls).toEqual(["/servers/team/events?run=7&after=0"]);
  });

  it("hangs up when stopped", async () => {
    let signal: AbortSignal | undefined;
    const stop = subscribeEvents({
      fetch: (_url: string, init?: RequestInit) => {
        signal = init?.signal ?? undefined;
        return new Promise<Response>(() => {});
      },
      onEvent: () => {},
    });
    expect(signal?.aborted).toBe(false);
    stop();
    expect(signal?.aborted).toBe(true);
  });
});
