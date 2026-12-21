import { useEffect, useId, useState, type FormEvent } from "react";
import type { ApiClient } from "@/api/client";
import { startWork, type StartRequest, type StartResult } from "@/api/startWork";
import type { IntakeDoc } from "@/api/types";
import { Button } from "@/components/ui/button";
import { StartIntake } from "@/pages/intake/StartIntake";
import { NewPlanRun } from "@/pages/plan/NewPlanRun";
import { alertClass, fieldClass, savedClass } from "@/pages/projects/fields";
import { epicHref, intakeHref } from "@/routes";

const keyPattern = /^[A-Za-z][A-Za-z0-9]*-\d+$/;

// Work is what the box was given: ticket keys, and any document links.
interface Work {
  keys: string[];
  links: string[];
}

export function parseWork(input: string): Work {
  const out: Work = { keys: [], links: [] };
  for (const t of input.split(/[\s,]+/).filter(Boolean)) {
    if (keyPattern.test(t)) out.keys.push(t.toUpperCase());
    else out.links.push(t);
  }
  return out;
}

// requestOf is what the box asks afm to start: a document link with its
// epic's key, one key (an epic's, or else a ticket's), or ticket keys.
function requestOf(w: Work): StartRequest {
  const [key, other] = w.keys;
  const [link, ...more] = w.links;
  if (link !== undefined) {
    if (more.length > 0 || key === undefined || other !== undefined) {
      // A document always comes with its epic's key: afm makes no epic in
      // the tracker.
      throw new Error("A document link needs the key of the epic it is for: add the epic key, such as DEV-1 docs/prd.md.");
    }
    return { epic: key, path: link };
  }
  if (key === undefined) throw new Error("Give ticket keys, an epic key or a requirements document link.");
  return other === undefined ? { epic: key } : { tickets: w.keys };
}

interface Said {
  ok: boolean;
  text: string;
  epic?: string;
}

// saidOf is what afm did, in words: on another server it says which, and
// links nothing here, as the epic's page is on that server.
function saidOf(r: StartResult, own?: string): Said {
  const here = r.server === "" || r.server === own;
  return here ? { ok: true, text: r.result, ...(r.epic ? { epic: r.epic } : {}) } : { ok: true, text: `Started on ${r.server}: ${r.result}` };
}

// StartWork is + Start work: one box for ticket keys, an epic key or a
// requirements document link. afm picks the server whose kept project
// tracks the keys' team (POST /start), and the planner each ticket's repo.
export function StartWork({ own, onStarted }: { own?: string; onStarted: () => void }) {
  const id = useId();
  const [input, setInput] = useState("");
  const [busy, setBusy] = useState(false);
  const [said, setSaid] = useState<Said>();

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setSaid(undefined);
    try {
      setSaid(saidOf(await startWork(requestOf(parseWork(input))), own));
      onStarted();
    } catch (err) {
      setSaid({ ok: false, text: err instanceof Error ? err.message : String(err) });
    } finally {
      setBusy(false);
    }
  }

  return (
    <form aria-label="Start work" onSubmit={(e) => void submit(e)} className="flex flex-col gap-2">
      <label htmlFor={`${id}-work`} className="text-sm font-semibold">
        Ticket keys, an epic key or a requirements document link
      </label>
      <div className="flex flex-wrap gap-2">
        <input
          id={`${id}-work`}
          value={input}
          onChange={(e) => setInput(e.target.value)}
          placeholder="DEV-1, DEV-2 or DEV-10 docs/prd.md"
          className={`${fieldClass} flex-[1_1_240px] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent`}
        />
        <Button type="submit" disabled={busy || !input.trim()}>
          Start work
        </Button>
      </div>
      {busy && <p className="m-0 text-sm text-muted">Planning: the architect takes a minute or two.</p>}
      {said && (
        <p role={said.ok ? "status" : "alert"} className={said.ok ? savedClass : alertClass}>
          {said.text}
          {said.epic && (
            <>
              {" "}
              <a href={epicHref(said.epic)}>Open {said.epic}</a>
            </>
          )}
        </p>
      )}
    </form>
  );
}

// StartMore are + Start work's other ways in: picking a kept
// project's ready tickets to plan (feature 12, once Plans' New run), and
// uploading a requirements document (feature 14, once Intake's).
export function StartMore({ client, onStarted }: { client: ApiClient; onStarted: () => void }) {
  const [way, setWay] = useState<"pick" | "upload">();
  const [docs, setDocs] = useState<IntakeDoc[]>();
  const toggle = (w: "pick" | "upload") => setWay((cur) => (cur === w ? undefined : w));
  useEffect(() => {
    if (way !== "upload" || docs) return;
    client.intakes().then(setDocs, () => setDocs([]));
  }, [client, way, docs]);
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap gap-2">
        <Button variant="ghost" className="border border-line" aria-expanded={way === "pick"} onClick={() => toggle("pick")}>
          Pick tickets from a project
        </Button>
        <Button variant="ghost" className="border border-line" aria-expanded={way === "upload"} onClick={() => toggle("upload")}>
          Upload a requirements document
        </Button>
      </div>
      {way === "pick" && <NewPlanRun client={client} onCancel={() => setWay(undefined)} onPlanned={onStarted} />}
      {way === "upload" && docs && (
        <StartIntake
          client={client}
          docs={docs}
          onStarted={(d) => {
            onStarted();
            window.location.hash = intakeHref(d.id);
          }}
        />
      )}
    </div>
  );
}
