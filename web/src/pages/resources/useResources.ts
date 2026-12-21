import { useEffect, useState } from "react";
import { ApiError, type ApiClient } from "@/api/client";
import type { Run, RunResources, Sample } from "@/api/types";
import type { Subscribe } from "@/shell/useShell";

export interface ResourcesData {
  sample?: Sample | null; // null: the run has no reading yet
  run?: Run;
  peaks?: RunResources;
  error: string;
}

// useResources follows a run's latest reading, its limits and its peaks,
// read again on each of the run's events, since a sample is one.
export function useResources(client: ApiClient, subscribe: Subscribe, run: number | "latest"): ResourcesData {
  const [data, setData] = useState<ResourcesData>({ error: "" });

  useEffect(() => {
    let alive = true;
    const set = (d: Partial<ResourcesData>) => alive && setData((old) => ({ ...old, ...d }));
    const fail = (err: unknown) => set({ error: err instanceof Error ? err.message : String(err) });
    // A burst of events, such as the history at the stream's start, reads
    // at most twice: once now and once after the burst.
    let busy = false;
    let again = false;
    const load = () => {
      if (busy) {
        again = true;
        return;
      }
      busy = true;
      const sample = client
        .resources(run)
        // A run with no sample yet comes as plan usage alone, with no time.
        .then((s) => set({ sample: s.at ? s : null, error: "" }))
        .catch((err: unknown) => (err instanceof ApiError && err.status === 404 ? set({ sample: null }) : fail(err)));
      const status = client.runStatus(run).then((s) => set({ run: s.run }), fail);
      const peaks = client.runResources(run).then((p) => set({ peaks: p }), fail);
      void Promise.allSettled([sample, status, peaks]).then(() => {
        busy = false;
        if (again && alive) {
          again = false;
          load();
        }
      });
    };
    load();
    const stop = subscribe({ run, onEvent: load });
    return () => {
      alive = false;
      stop();
    };
  }, [client, subscribe, run]);

  return data;
}

// useNow is the time, moved on each minute so countdowns stay true.
export function useNow(): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 60_000);
    return () => clearInterval(t);
  }, []);
  return now;
}
