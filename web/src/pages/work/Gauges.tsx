import type { WorkServer } from "@/api/work";
import { Card } from "@/components/ui/card";
import { gb, pct, serverName } from "./format";

// Gauges are each server's: tickets building against the builder limit,
// how many the plan holds apart and why, Claude usage, memory free for more
// builders, and disk.
export function Gauges({ servers }: { servers: WorkServer[] }) {
  return (
    <section aria-label="Gauges" className="flex flex-wrap gap-4">
      {servers.map((s) => (
        <Card key={s.name} role="group" aria-label={`Gauges of ${serverName(s.name)}`} className="flex min-w-[260px] flex-[1_1_300px] flex-col gap-2">
          <h2 className="m-0 text-base font-semibold">{serverName(s.name)}</h2>
          {s.error ? (
            <p role="alert" className="m-0 text-[#9A3412]">
              Not read: {s.error}
            </p>
          ) : (
            <Readings server={s} />
          )}
        </Card>
      ))}
    </section>
  );
}

function Readings({ server }: { server: WorkServer }) {
  const g = server.gauges;
  const room = g.builder_memory_bytes ? Math.floor(g.memory_free_bytes / g.builder_memory_bytes) : undefined;
  return (
    <dl className="m-0 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
      <dt className="text-muted">Building</dt>
      <dd className="m-0">
        {g.building} of {g.builders} builders
      </dd>
      <dt className="text-muted">Held apart</dt>
      <dd className="m-0">
        {g.held_apart} by the plan
        {g.holds.length > 0 && (
          <ul className="m-0 list-none p-0 text-xs text-muted">
            {g.holds.map((h) => (
              <li key={`${h.run}/${h.ticket}`}>
                {h.ticket}: {h.why}
              </li>
            ))}
          </ul>
        )}
      </dd>
      <dt className="text-muted">Claude usage</dt>
      <dd className="m-0">
        {g.usage === undefined ? "not read yet" : `${pct(g.usage)} of the week`}
        {g.usage_max ? `, new tickets stop at ${pct(g.usage_max)}` : ""}
      </dd>
      <dt className="text-muted">Memory free</dt>
      <dd className="m-0">
        {g.memory_total_bytes ? `${gb(g.memory_free_bytes)} of ${gb(g.memory_total_bytes)}` : "not read yet"}
        {room !== undefined && `, room for ${room} more builder${room === 1 ? "" : "s"}`}
      </dd>
      <dt className="text-muted">Disk free</dt>
      <dd className="m-0">{g.disk_free_bytes ? gb(g.disk_free_bytes) : "not read yet"}</dd>
    </dl>
  );
}
