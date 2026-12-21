import { useEffect, useId, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { WorkerMachine } from "@/api/setup";
import type { FeedItem, FeedOption } from "@/api/types";
import { Button } from "@/components/ui/button";
import { alertClass, fieldClass } from "@/pages/projects/fields";

interface Props {
  item: FeedItem;
  client: ApiClient;
  local: boolean;
  act: (o: FeedOption, text: string) => Promise<string | undefined>;
}

const same = (a: string[], b: string[]) => [...a].sort().join(",") === [...b].sort().join(",");

// MachineJoin is a machine asking to join, opened in Needs you:
// what afm proposes is ticked, and Approve takes it in one click; unticking
// a server or repo, or lowering the slots, approves that instead. Nothing
// it did not offer can be ticked, so adjusting only narrows.
export function MachineJoin({ item, client, local, act }: Props) {
  const id = useId();
  const [m, setM] = useState<WorkerMachine>();
  const [servers, setServers] = useState<string[]>([]);
  const [repos, setRepos] = useState<string[]>([]);
  const [slots, setSlots] = useState(0);
  const [why, setWhy] = useState("");
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (!item.machine) return;
    (local ? client : client.on(item.server)).worker(item.machine).then(
      (got) => {
        setM(got);
        const rec = got.recommendation;
        setServers(rec?.servers ?? []);
        setRepos(rec?.repos ?? []);
        setSlots(rec?.slots ?? 0);
      },
      (err: unknown) => setError(err instanceof Error ? err.message : String(err)),
    );
  }, [client, item.machine, item.server, local]);

  const option = (oid: string) => item.options.find((o) => o.id === oid);
  async function take(o: FeedOption | undefined, text: string) {
    if (!o) return;
    setBusy(true);
    setError(await act(o, text));
    setBusy(false);
  }
  function approve() {
    const rec = m?.recommendation;
    if (rec && same(servers, rec.servers) && same(repos, rec.repos) && slots === rec.slots) {
      void take(option("approve"), "");
      return;
    }
    void take(option("adjust"), JSON.stringify({ servers, repos, slots }));
  }
  const toggle = (list: string[], set: (l: string[]) => void, v: string) => set(list.includes(v) ? list.filter((x) => x !== v) : [...list, v]);
  const offeredServers = m?.servers_offered.includes("*") ? (m.recommendation?.servers ?? []) : (m?.servers_offered ?? []);

  return (
    <div className="flex flex-col gap-3">
      {m && (
        <>
          <fieldset className="m-0 flex flex-wrap gap-3 border-0 p-0">
            <legend className="mb-1 text-sm font-semibold">Servers</legend>
            {offeredServers.map((s) => (
              <label key={s} className="flex items-center gap-1 text-sm">
                <input type="checkbox" checked={servers.includes(s)} onChange={() => toggle(servers, setServers, s)} />
                {s}
              </label>
            ))}
          </fieldset>
          <fieldset className="m-0 flex flex-wrap gap-3 border-0 p-0">
            <legend className="mb-1 text-sm font-semibold">Repos</legend>
            {m.repos_offered.map((r) => (
              <label key={r} className="flex items-center gap-1 text-sm">
                <input type="checkbox" checked={repos.includes(r)} onChange={() => toggle(repos, setRepos, r)} />
                {r}
              </label>
            ))}
          </fieldset>
          <label htmlFor={`${id}-slots`} className="flex items-center gap-2 text-sm font-semibold">
            Slots
            <input
              id={`${id}-slots`}
              type="number"
              min={0}
              max={m.slots_offered}
              value={slots}
              onChange={(e) => setSlots(Math.max(0, Math.min(m.slots_offered, Number(e.target.value))))}
              className={`${fieldClass} w-20`}
            />
            <span className="font-normal text-muted">of {m.slots_offered} offered</span>
          </label>
        </>
      )}
      <label htmlFor={`${id}-why`} className="text-sm font-semibold">
        Why, if you decline
      </label>
      <input id={`${id}-why`} value={why} onChange={(e) => setWhy(e.target.value)} className={fieldClass} />
      <div className="flex flex-wrap gap-2">
        <Button aria-label="Approve, recommended" disabled={busy || !m} onClick={approve}>
          Approve
        </Button>
        <Button variant="ghost" className="border border-line" disabled={busy} onClick={() => void take(option("decline"), why.trim())}>
          Decline
        </Button>
      </div>
      {error && (
        <p role="alert" className={alertClass}>
          {error}
        </p>
      )}
    </div>
  );
}
