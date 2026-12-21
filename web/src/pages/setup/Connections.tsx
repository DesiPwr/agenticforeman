import { useEffect, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { Connection } from "@/api/setup";
import { Button } from "@/components/ui/button";
import { Section } from "@/components/ui/section";
import { cn } from "@/lib/utils";
import { alertClass, message, stateBadge } from "./common";

// Connections are everything afm's work reaches, each with its live state:
// the tracker, the code host, each MCP server the pack names and the
// operator's Claude session. A red one says what to do.
export function Connections({ client }: { client: ApiClient }) {
  const [list, setList] = useState<Connection[]>();
  const [error, setError] = useState<string>();
  const [checking, setChecking] = useState(false);
  useEffect(() => {
    client.connections().then(setList, (err: unknown) => setError(message(err)));
  }, [client]);

  async function again() {
    setChecking(true);
    setError(undefined);
    try {
      setList(await client.connections(true));
    } catch (err) {
      setError(message(err));
    } finally {
      setChecking(false);
    }
  }

  return (
    <Section id="setup-connections" title="Connections">
      <div className="flex flex-col gap-3 px-4.5 py-3.5">
        {error && (
          <p role="alert" className={alertClass}>
            The connections could not be checked: {error}
          </p>
        )}
        {list === undefined && !error && <p className="m-0 text-muted">Checking the connections…</p>}
        <ul aria-label="Connections" className="m-0 flex list-none flex-col divide-y divide-line p-0">
          {list?.map((c) => (
            <li key={c.name} className="flex flex-col gap-1 py-2">
              <span className="flex flex-wrap items-center gap-2">
                <span className={cn("rounded-full px-2.5 py-0.5 text-xs font-semibold", stateBadge[c.state].badge)}>{stateBadge[c.state].label}</span>
                <span className="font-semibold">{c.label}</span>
              </span>
              {c.state === "down" && (
                <>
                  {c.detail && <span className="text-sm text-muted">{c.detail}</span>}
                  {c.fix && <span className="text-sm text-[#991B1B]">{c.fix}</span>}
                </>
              )}
            </li>
          ))}
        </ul>
        <div>
          <Button variant="ghost" disabled={checking} onClick={() => void again()}>
            {checking ? "Checking…" : "Check again"}
          </Button>
        </div>
      </div>
    </Section>
  );
}
