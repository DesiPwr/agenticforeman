import { useEffect, useRef, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { TryResult, TryStep } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Section } from "@/components/ui/section";
import { bytes } from "@/pages/ticket/model";
import { alertClass } from "./fields";

const seconds = (ns = 0) => `${(ns / 1e9).toFixed(1)}s`;

const statusClass: Record<TryStep["status"], string> = {
  running: "text-muted",
  passed: "text-[#166534]",
  failed: "text-[#9A3412]",
  interrupted: "text-muted",
};

// withStep is steps with s: a step's end replaces its start.
function withStep(steps: TryStep[], s: TryStep): TryStep[] {
  const i = steps.findLastIndex((x) => x.name === s.name && x.status === "running");
  if (s.status === "running" || i < 0) return [...steps, s];
  return steps.map((x, j) => (j === i ? s : x));
}

// TryPanel tries a project's ticket stack as afm stack try does, showing
// each step as it ends. Stopping, or leaving the page, hangs up, and the
// server then tears the stack down.
export function TryPanel({ client, project, onClose }: { client: ApiClient; project: string; onClose: () => void }) {
  const [steps, setSteps] = useState<TryStep[]>([]);
  const [result, setResult] = useState<TryResult>();
  const [error, setError] = useState<string>();
  const [stopped, setStopped] = useState(false);
  const abort = useRef<AbortController | null>(null);

  useEffect(() => {
    const ac = new AbortController();
    abort.current = ac;
    client.tryStack(project, (s) => setSteps((prev) => withStep(prev, s)), ac.signal).then(setResult, (err: unknown) => {
      if (ac.signal.aborted) return;
      setError(err instanceof Error ? err.message : String(err));
    });
    return () => ac.abort();
  }, [client, project]);

  const done = result !== undefined || error !== undefined || stopped;
  const id = `try-${project}`;
  return (
    <Section id={id} title={`Stack try: ${project}`}>
      <div className="flex flex-col gap-3 px-4.5 py-3.5">
        <ul className="m-0 flex list-none flex-col gap-1 p-0 font-mono text-[13px]">
          {steps.map((s, i) => (
            <li key={i} className="flex flex-wrap gap-x-3">
              <span className="min-w-60">{s.name}</span>
              <span className={statusClass[s.status]}>{s.status === "running" ? "running..." : s.status}</span>
              {s.status !== "running" && <span className="text-muted">{seconds(s.took)}</span>}
            </li>
          ))}
        </ul>
        {error && (
          <p role="alert" className={alertClass}>
            The try could not run: {error}
          </p>
        )}
        {stopped && <p className="m-0 text-muted">The try was stopped; afm serve is tearing the stack down.</p>}
        {result && <TryOutcome result={result} />}
        <div className="flex gap-2">
          {!done && (
            <Button
              variant="ghost"
              onClick={() => {
                setStopped(true);
                abort.current?.abort();
              }}
            >
              Stop the try
            </Button>
          )}
          {done && (
            <Button variant="ghost" onClick={onClose}>
              Close
            </Button>
          )}
        </div>
      </div>
    </Section>
  );
}

function TryOutcome({ result }: { result: TryResult }) {
  const f = result.failed;
  return (
    <div className="flex flex-col gap-2">
      <p className="m-0 flex flex-wrap gap-x-3 text-[13px] text-muted">
        {result.recipe && <span className="font-mono">[stacks.{result.recipe}]</span>}
        {result.peak_memory ? <span>Peak memory {bytes(result.peak_memory)}</span> : null}
      </p>
      {f && (
        <>
          <h3 className="m-0 text-sm font-semibold">The end of {f.name}'s output</h3>
          <pre className="m-0 overflow-x-auto rounded-lg bg-bar-raised p-3 text-[12px] text-bar-ink">{f.output}</pre>
          {f.logs && (
            <>
              <h3 className="m-0 text-sm font-semibold">Service logs</h3>
              <pre className="m-0 overflow-x-auto rounded-lg bg-bar-raised p-3 text-[12px] text-bar-ink">{f.logs}</pre>
            </>
          )}
        </>
      )}
      {result.kept && (
        <>
          <h3 className="m-0 text-sm font-semibold">Kept for you to look at</h3>
          <pre className="m-0 overflow-x-auto text-[12px]">{result.kept.reach.join("\n")}</pre>
          <h3 className="m-0 text-sm font-semibold">Remove it with</h3>
          <pre className="m-0 overflow-x-auto text-[12px]">{result.kept.remove.join("\n")}</pre>
        </>
      )}
      <p className="m-0 font-semibold">
        {result.interrupted
          ? "The try was interrupted."
          : f
            ? `The stack failed at ${f.name}.`
            : "The stack passed: a run's ticket stacks will start."}
      </p>
    </div>
  );
}
