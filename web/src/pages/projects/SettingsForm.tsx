import { useState, type FormEvent } from "react";
import type { SettingsEdit } from "@/api/client";
import type { Settings } from "@/api/types";
import { Button } from "@/components/ui/button";
import { alertClass, Field, fieldClass, labelOf, refusalOf, savedClass, type Refusal } from "./fields";

type Key = keyof Settings;

// The settings in the order the form shows them, each a whole number, a
// duration written as text, or a share of the plan from 0 to 1.
const groups: { title: string; keys: Key[] }[] = [
  { title: "Agents", keys: ["builders", "qa", "reviewers", "max_agents", "max_sandbox"] },
  { title: "Time", keys: ["turn_timeout", "check_timeout", "poll", "review_rounds"] },
  { title: "Usage", keys: ["usage_max", "weekly_cap"] },
  { title: "Machine", keys: ["cpu_idle_floor"] },
];

const durations = new Set<Key>(["turn_timeout", "check_timeout", "poll"]);
const shares = new Set<Key>(["usage_max", "weekly_cap"]);

const hints: Partial<Record<Key, string>> = {
  builders: "Most at once; 0 takes the pack's",
  qa: "Most at once; 0 takes the pack's",
  reviewers: "Most at once; 0 takes the pack's",
  max_agents: "All roles at once; 0 takes the pack's",
  max_sandbox: "Live sandboxes at once",
  turn_timeout: "Longest one agent turn runs, not counting its waits on checks, such as 90m",
  check_timeout: "Longest the checks run, such as 30m",
  poll: "How often the run looks for work, such as 1m",
  review_rounds: "Fix rounds after review",
  usage_max: "0 to 1: no new agent starts at this share of the plan; 0 for 0.8",
  weekly_cap: "0 to 1: the run stops at this share of the week; 0 for 0.95",
};

// idleFloorHint says the CPU idle floor in force and whether it is the
// default.
function idleFloorHint(s: Settings) {
  const floor = s.cpu_idle_floor > 0 ? `${s.cpu_idle_floor}%` : "off";
  return `No new agent starts under this percent of CPU idle; 0 for off. In force: ${floor}${s.cpu_idle_floor_default ? " (default)" : ""}`;
}

type Values = Record<Key, string>;

const valuesOf = (s: Settings) => Object.fromEntries(Object.entries(s).map(([k, v]) => [k, String(v)])) as Values;

// editOf names only the settings that differ from was. A number is sent as
// one when it reads as one, and as typed when not, so the server says what
// is wrong with it.
function editOf(was: Values, now: Values): SettingsEdit {
  const edit: SettingsEdit = {};
  for (const k of Object.keys(now) as Key[]) {
    const v = now[k].trim();
    if (v === was[k]) continue;
    edit[k] = durations.has(k) || v === "" || Number.isNaN(Number(v)) ? v : Number(v);
  }
  return edit;
}

interface Props {
  initial: Settings;
  // save keeps the change and returns the settings as kept, or throws the
  // server's refusal. initial is then those settings, as the page has them.
  save: (edit: SettingsEdit) => Promise<Settings>;
  // onRefused takes a refusal of who is changing them, shown by the page.
  onRefused: (r: Refusal) => boolean;
}

// SettingsForm edits a project's settings in place. Its runs take a kept
// change from their next scaler tick.
export function SettingsForm({ initial, save, onRefused }: Props) {
  const [v, setV] = useState(() => valuesOf(initial));
  const [refusal, setRefusal] = useState<Refusal>();
  const [saved, setSaved] = useState<string>();
  const [busy, setBusy] = useState(false);
  const hintOf = (k: Key) => (k === "cpu_idle_floor" ? idleFloorHint(initial) : hints[k]);
  const owned = groups.flatMap((g) => g.keys) as string[];

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setRefusal(undefined);
    setSaved(undefined);
    const edit = editOf(valuesOf(initial), v);
    if (Object.keys(edit).length === 0) {
      setSaved("Nothing to save: no setting changed.");
      return;
    }
    setBusy(true);
    try {
      // The kept values replace what was typed: the server writes "90m"
      // back as "1h30m0s".
      setV(valuesOf(await save(edit)));
      setSaved("Saved. Running builds take it from their next tick.");
    } catch (err) {
      const r = refusalOf(err);
      if (r.field && !owned.includes(r.field) && onRefused(r)) return;
      setRefusal(r);
    } finally {
      setBusy(false);
    }
  }

  const other = refusal && (!refusal.field || !owned.includes(refusal.field));
  return (
    <form aria-label="Settings" noValidate onSubmit={onSubmit} className="flex flex-col gap-5">
      {groups.map((g) => (
        <fieldset key={g.title} className="m-0 flex flex-col gap-3 border-0 p-0">
          <legend className="mb-2 text-[13px] font-semibold text-muted uppercase">{g.title}</legend>
          <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
            {g.keys.map((k) => (
              <Field key={k} id={`setting-${k}`} label={labelOf(k)} hint={hintOf(k)} error={refusal?.field === k ? refusal.text : undefined}>
                {(p) => (
                  <input
                    {...p}
                    type={durations.has(k) ? "text" : "number"}
                    step={shares.has(k) ? "0.01" : "1"}
                    inputMode={durations.has(k) ? "text" : shares.has(k) ? "decimal" : "numeric"}
                    className={`${fieldClass} ${durations.has(k) ? "font-mono" : ""}`}
                    value={v[k]}
                    onChange={(e) => setV((o) => ({ ...o, [k]: e.target.value }))}
                  />
                )}
              </Field>
            ))}
          </div>
        </fieldset>
      ))}
      {other && (
        <p role="alert" className={alertClass}>
          {refusal.text}
        </p>
      )}
      {saved && (
        <p role="status" className={savedClass}>
          {saved}
        </p>
      )}
      <div>
        <Button type="submit" disabled={busy}>
          Save settings
        </Button>
      </div>
    </form>
  );
}
