import { refusal, serverBase, type Fetch } from "./client";
import type { AfmEvent } from "./types";

// live: the stream is open. reconnecting: it dropped, as it does when afm
// serve restarts, and is being opened again. signed-out: the server refused
// the browser, so trying again cannot help.
export type StreamState = "live" | "reconnecting" | "signed-out";

export interface EventOptions {
  onEvent: (e: AfmEvent) => void;
  onState?: (s: StreamState) => void;
  run?: number | "latest";
  // intake follows that intake's own stream instead of a run's.
  intake?: number;
  // home follows GET /home/events instead, whose home_changed events say
  // Home and the epics' pages may have changed.
  home?: boolean;
  // server follows that named server's stream through this one; "" or
  // none is this server's.
  server?: string;
  after?: number;
  fetch?: Fetch;
  // wait pauses before a reconnect; tests skip the pause.
  wait?: (ms: number, signal: AbortSignal) => Promise<void>;
  // delays are the pauses before each reconnect in a row; the last repeats.
  delays?: number[];
}

const defaultDelays = [500, 1000, 2000, 5000];

// subscribeEvents follows GET /events, or an intake's GET
// /intake/{id}/events, opening it again from the last event
// seen whenever it drops, until the returned function is called. It reads
// the stream with fetch rather than EventSource: afm names each event by
// its kind, which EventSource only hands to a listener for that name, and
// EventSource gives up for good on a refused reconnect.
export function subscribeEvents(o: EventOptions): () => void {
  const fetch = o.fetch ?? ((url, init) => window.fetch(url, init));
  const wait = o.wait ?? sleep;
  const delays = o.delays ?? defaultDelays;
  const run = o.run ?? "latest";
  const path = serverBase(o.server ?? "") + (o.home
    ? "/home/events?"
    : o.intake !== undefined
      ? `/intake/${o.intake}/events?`
      : `/events?run=${encodeURIComponent(String(run))}&`);
  const stop = new AbortController();
  let after = o.after ?? 0;

  async function loop() {
    let failures = 0;
    while (!stop.signal.aborted) {
      try {
        const res = await fetch(`${path}after=${after}`, {
          headers: { Accept: "text/event-stream" },
          credentials: "same-origin",
          signal: stop.signal,
        });
        if (res.status === 401) {
          o.onState?.("signed-out");
          return;
        }
        if (!res.ok || !res.body) throw await refusal(res);
        o.onState?.("live");
        failures = 0;
        await readFrames(res.body, (e) => {
          after = e.id;
          o.onEvent(e);
        });
      } catch {
        // A dropped or refused stream is opened again below.
      }
      if (stop.signal.aborted) return;
      o.onState?.("reconnecting");
      await wait(delays[Math.min(failures, delays.length - 1)] ?? 1000, stop.signal);
      failures++;
    }
  }
  void loop();
  return () => stop.abort();
}

// readFrames calls fn with each event in an event stream until it ends.
// Only data lines matter: an event's ID and kind are in its JSON too.
async function readFrames(body: ReadableStream<Uint8Array>, fn: (e: AfmEvent) => void): Promise<void> {
  const reader = body.getReader();
  const text = new TextDecoder();
  let buf = "";
  for (;;) {
    const { value, done } = await reader.read();
    if (done) return;
    buf += text.decode(value, { stream: true });
    let end: number;
    while ((end = buf.indexOf("\n\n")) >= 0) {
      const frame = buf.slice(0, end);
      buf = buf.slice(end + 2);
      for (const line of frame.split("\n")) {
        if (line.startsWith("data: ")) fn(JSON.parse(line.slice(6)) as AfmEvent);
      }
    }
  }
}

function sleep(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const t = setTimeout(resolve, ms);
    signal.addEventListener("abort", () => {
      clearTimeout(t);
      resolve();
    });
  });
}
