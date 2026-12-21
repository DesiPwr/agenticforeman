import { useEffect, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { RunSummary } from "@/api/types";
import { Select } from "@/components/ui/select";

// RunPicker chooses the run a view shows, by moving the address to hrefOf
// the run picked; the latest run is hrefOf with none (feature 34's run
// picker).
export function RunPicker({ client, id, run, hrefOf }: { client: ApiClient; id: string; run?: number; hrefOf: (run?: number) => string }) {
  const [runs, setRuns] = useState<RunSummary[]>([]);
  useEffect(() => {
    // A view still works without the list: it shows the run it names.
    client.runs().then(setRuns, () => setRuns([]));
  }, [client]);
  const pick = (v: string) => {
    window.location.hash = hrefOf(v === "latest" ? undefined : Number(v));
  };
  return (
    <Select id={`${id}-run`} label="Run" value={run ?? "latest"} onChange={(e) => pick(e.target.value)} className="min-w-56">
      <option value="latest">Latest run</option>
      {runs.map(({ run: r }) => (
        <option key={r.id} value={r.id}>
          Run {r.id} · {r.epic}
        </option>
      ))}
    </Select>
  );
}
