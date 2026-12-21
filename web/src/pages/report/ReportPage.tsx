import { useEffect, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { Report } from "@/api/types";
import { RunTotals } from "@/board/RunTotals";
import { Button } from "@/components/ui/button";
import { RunPicker } from "@/pages/RunPicker";
import { reportHref } from "@/routes";
import { Lines, NeedsYou, SpendByRole, Totals } from "./Sections";

const alert = "rounded-[14px] border border-[#FED7AA] bg-[#FFEDD5] p-4 text-[#9A3412]";
const message = (err: unknown) => (err instanceof Error ? err.message : String(err));

// ReportPage is a run's morning report as cards: what needs a person, each
// ticket's line, and the run's totals, with the same page as Markdown to
// paste into a chat. No run means the latest.
export function ReportPage({ client, run }: { client: ApiClient; run?: number }) {
  const [report, setReport] = useState<Report>();
  const [error, setError] = useState<string>();
  const [copied, setCopied] = useState<string>();

  useEffect(() => {
    let live = true;
    client.report(run ?? "latest").then(
      (r) => live && setReport(r),
      (err: unknown) => live && setError(message(err)),
    );
    return () => {
      live = false;
    };
  }, [client, run]);

  async function copy(markdown: string) {
    try {
      await navigator.clipboard.writeText(markdown);
      setCopied("Copied the report as Markdown.");
    } catch (err) {
      setCopied(`The report could not be copied: ${message(err)}`);
    }
  }

  return (
    <>
      <div className="flex flex-wrap items-end justify-between gap-3">
        <h1 className="m-0 text-2xl font-bold tracking-tight">
          {report ? `Morning report · Run ${report.run.id} · ${report.run.epic}` : "Reports"}
        </h1>
        <div className="flex flex-wrap items-end gap-2">
          <RunPicker client={client} id="reports" run={run} hrefOf={(r) => reportHref(r)} />
          {report && (
            <Button disabled={!report.markdown} onClick={() => void copy(report.markdown ?? "")}>
              Copy as Markdown
            </Button>
          )}
        </div>
      </div>
      {copied && (
        <p role="status" className="m-0 text-muted">
          {copied}
        </p>
      )}
      {error && !report && (
        <p role="alert" className={alert}>
          The report could not be read: {error}
        </p>
      )}
      {!report && !error && <p className="text-muted">Loading the report…</p>}
      {report && (
        <>
          <RunTotals report={report} />
          <NeedsYou report={report} />
          <Lines report={report} />
          <div className="flex flex-wrap items-start gap-5">
            <Totals report={report} />
            <SpendByRole usage={report.usage} />
          </div>
        </>
      )}
    </>
  );
}
