import { useEffect, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { Switch } from "@/api/setup";
import { Section } from "@/components/ui/section";
import { cn } from "@/lib/utils";
import { alertClass, message } from "./common";

// Switches are the switches for what afm does without asking, each with
// one line on what it means, flipped through the API.
export function Switches({ client }: { client: ApiClient }) {
  const [list, setList] = useState<Switch[]>();
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState<string>();
  useEffect(() => {
    client.switches().then(setList, (err: unknown) => setError(message(err)));
  }, [client]);

  async function flip(s: Switch) {
    setBusy(s.name);
    setError(undefined);
    try {
      const got = await client.setSwitch(s.name, !s.on);
      setList((l) => l?.map((x) => (x.name === got.name ? got : x)));
    } catch (err) {
      setError(`${s.label}: ${message(err)}`);
    } finally {
      setBusy(undefined);
    }
  }

  return (
    <Section id="setup-switches" title="What afm does without asking">
      <div className="flex flex-col gap-3 px-4.5 py-3.5">
        <p className="m-0 text-sm text-muted">Approving or starting a plan always waits on you: no switch does it.</p>
        {error && (
          <p role="alert" className={alertClass}>
            {error}
          </p>
        )}
        {list === undefined && !error && <p className="m-0 text-muted">Reading the switches…</p>}
        <ul className="m-0 flex list-none flex-col gap-3 p-0">
          {list?.map((s) => (
            <li key={s.name} className="flex items-start gap-3">
              <button
                type="button"
                role="switch"
                aria-checked={s.on}
                aria-describedby={`switch-${s.name}-means`}
                disabled={busy !== undefined}
                onClick={() => void flip(s)}
                className={cn(
                  "mt-0.5 inline-flex min-h-10 min-w-16 shrink-0 items-center justify-center rounded-full px-3 text-xs font-semibold",
                  s.on ? "bg-[#DCFCE7] text-[#166534]" : "bg-[#F3F4F6] text-[#374151]",
                )}
              >
                <span className="sr-only">{s.label}</span>
                <span aria-hidden="true">{s.on ? "On" : "Off"}</span>
              </button>
              <div className="min-w-0">
                <p className="m-0 font-semibold">{s.label}</p>
                <p id={`switch-${s.name}-means`} className="m-0 text-sm text-muted">
                  {s.means}
                </p>
                {s.by && <p className="m-0 text-xs text-muted">Set by {s.by}.</p>}
              </div>
            </li>
          ))}
        </ul>
      </div>
    </Section>
  );
}
