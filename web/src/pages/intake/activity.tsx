import { useEffect } from "react";
import type { Activity, ActivityLine } from "@/api/types";
import { clock } from "@/pages/intake/model";
import { ticketHref } from "@/routes";
import type { Subscribe } from "@/shell/useShell";
import { needHref, type Of } from "./needs";

// ActivityLines are an epic's Now and Next lines as the server words them
// (GET /epics/{epic}), the error afm hit, and, while a run builds, its
// latest steps, each ticket opening its side panel.
export function ActivityLines({ activity: a, of }: { activity: Activity; of: Of }) {
  return (
    <div className="flex flex-col gap-1 text-sm">
      <Line label="Now" line={a.now} of={of} />
      <Line label="Next" line={a.next} of={of} />
      {a.problem && (
        <p role="alert" aria-label="Problem" className="m-0 rounded-lg border border-[#FED7AA] bg-[#FFEDD5] px-3 py-2 text-[#9A3412]">
          {a.problem.text}
          {a.problem.at && <> (at {clock(a.problem.at)})</>}. {a.problem.then}
        </p>
      )}
      {a.feed.length > 0 && (
        <ul aria-label="Latest steps" className="m-0 flex list-none flex-col gap-0.5 p-0 text-muted">
          {a.feed.map((s, i) => (
            <li key={`${s.at}-${s.ticket}-${i}`}>
              {clock(s.at)} <a href={ticketHref(s.ticket, s.run)}>{s.ticket}</a> {s.agent}: {s.text}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function Line({ label, line, of }: { label: string; line: ActivityLine; of: Of }) {
  const text = line.link ? <a href={needHref(line.link, of)}>{line.text}</a> : line.text;
  return (
    <p role="status" aria-label={label} className={label === "Now" ? "m-0 font-semibold" : "m-0 text-muted"}>
      {label}: {text}
      {line.since && <>, since {clock(line.since)}</>}
    </p>
  );
}

// useLive reads again each time the server says an epic may have changed,
// and on each (re)connect of that stream, so a view moves on without a
// reload. Reads asked for while one is under way make one more read after
// it. read should be stable (useCallback): a new one opens the stream again.
export function useLive(events: Subscribe, read: () => Promise<unknown>) {
  useEffect(() => {
    let busy = false;
    let again = false;
    const go = () => {
      if (busy) {
        again = true;
        return;
      }
      busy = true;
      void read().finally(() => {
        busy = false;
        if (again) {
          again = false;
          go();
        }
      });
    };
    return events({ home: true, onEvent: go, onState: (s) => s === "live" && go() });
  }, [events, read]);
}
