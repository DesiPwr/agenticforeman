import { useEffect, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { PlanState, PlanView } from "@/api/types";
import { Card } from "@/components/ui/card";
import { cn } from "@/lib/utils";
import { planPoll } from "@/pages/intake/epic";
import { runHref } from "@/routes";
import { Decide } from "./Decide";
import { Foundation } from "./Foundation";
import { Progress } from "./Progress";
import {
  BuilderAllow,
  BuilderDeny,
  ConflictSets,
  ContractCycles,
  Decisions,
  Held,
  LeftOut,
  OrderLinks,
  RepoSources,
  SurfaceMap,
  Tickets,
  Timeline,
} from "./Sections";

const states: Record<PlanState, { label: string; badge: string }> = {
  waiting: { label: "Waiting for approval", badge: "text-[#854D0E] bg-[#FEF9C3]" },
  approved: { label: "Approved", badge: "text-[#166534] bg-[#DCFCE7]" },
  rejected: { label: "Rejected", badge: "text-[#9A3412] bg-[#FFEDD5]" },
  superseded: { label: "Superseded", badge: "text-[#374151] bg-[#F3F4F6]" },
  closed: { label: "Closed", badge: "text-[#374151] bg-[#F3F4F6]" },
  planning: { label: "Planning", badge: "text-[#1E40AF] bg-[#DBEAFE]" },
  failed: { label: "Failed", badge: "text-[#9A3412] bg-[#FFEDD5]" },
};

const alert = "rounded-[14px] border border-[#FED7AA] bg-[#FFEDD5] p-4 text-[#9A3412]";
const message = (err: unknown) => (err instanceof Error ? err.message : String(err));

// PlanPage is one run's plan, laid out for a person to approve or reject:
// its tickets in build order, the conflict sets, the tickets held for a
// person, the surface map and the architect's decisions.
export function PlanPage({ client, run }: { client: ApiClient; run: number }) {
  const [plan, setPlan] = useState<PlanView>();
  const [error, setError] = useState<string>();
  const [done, setDone] = useState<string>();

  useEffect(() => {
    client.runPlan(run).then(setPlan, (err: unknown) => setError(message(err)));
  }, [client, run]);
  // While the architect plans, read the plan again, so each decision shows
  // as it is recorded and the plan itself once it is.
  useEffect(() => {
    if (plan?.state !== "planning") return undefined;
    const t = setTimeout(() => client.runPlan(run).then(setPlan, (err: unknown) => setError(message(err))), planPoll);
    return () => clearTimeout(t);
  }, [client, run, plan]);

  async function decide(call: () => Promise<PlanView>, said: (p: PlanView) => string) {
    setError(undefined);
    try {
      const p = await call();
      setPlan(p);
      setDone(said(p));
    } catch (err) {
      setError(message(err));
    }
  }

  if (!plan) {
    return error ? (
      <p role="alert" className={alert}>
        Run {run}: {error}
      </p>
    ) : (
      <p className="text-muted">Loading the plan for run {run}…</p>
    );
  }
  const st = states[plan.state] ?? states.closed;
  if (plan.state === "planning" || plan.state === "failed") return <Unsaved plan={plan} badge={st} error={error} />;
  // A ticket may move to another repo only while the plan waits.
  const onMove =
    plan.state === "waiting" && (plan.repos ?? []).length > 1
      ? (ticket: string, repo: string) =>
          void decide(
            () => client.movePlanTicket(run, ticket, repo),
            () => `${ticket} is now built in ${repo}; its surfaces were classified again there.`,
          )
      : undefined;
  return (
    <>
      <div className="flex flex-wrap items-center gap-3">
        <h1 className="m-0 text-2xl font-bold tracking-tight">
          Plan for run {plan.run.id} · {plan.run.epic}
        </h1>
        <span className={cn("rounded-full px-2.5 py-0.5 text-xs font-semibold", st.badge)}>{st.label}</span>
      </div>
      <Standing plan={plan} />
      {error && (
        <p role="alert" className={alert}>
          {error}
        </p>
      )}
      {done && (
        <p role="status" className="rounded-[14px] border border-[#BBF7D0] bg-[#DCFCE7] p-4 text-[#166534]">
          {done}
          {plan.state === "approved" && plan.run.state !== "planned" && (
            <>
              {" "}
              <RunLink plan={plan} />.
            </>
          )}
        </p>
      )}
      {!done && plan.state === "approved" && plan.run.state !== "planned" && (
        <Card className="py-3.5">
          <RunLink plan={plan} />
        </Card>
      )}
      {plan.state === "waiting" && (
        <Decide
          onApprove={() =>
            void decide(
              () => client.approvePlan(run),
              (p) => (p.run.state === "planned" ? "Approved. afm run starts its run." : "Approved."),
            )
          }
          onReject={(reason) => void decide(() => client.rejectPlan(run, reason), () => "Rejected. Make a new plan with afm plan.")}
          onDismiss={() => void decide(() => client.dismissPlan(run), () => "Dismissed. It is kept here as superseded.")}
          onSplit={
            plan.foundation && !plan.foundation.decision
              ? (split) =>
                  void decide(
                    () => client.approvePlan(run, split),
                    (p) =>
                      split === "with"
                        ? `Approved with the foundation ${p.foundation?.key ?? ""} split out; it builds first.`
                        : "Approved as planned; the foundation is not offered again.",
                  )
              : undefined
          }
        />
      )}
      <Foundation plan={plan} />
      <RepoSources plan={plan} />
      <BuilderAllow run={plan.run} />
      <BuilderDeny plan={plan} />
      <Tickets plan={plan} onMove={onMove} />
      <LeftOut plan={plan} />
      <ContractCycles cycles={plan.contract_cycles} />
      <OrderLinks plan={plan} />
      <div className="flex flex-wrap items-start gap-5">
        <ConflictSets sets={plan.conflict_sets} />
        <Held held={plan.held} repos={plan.repos} onMove={onMove} />
      </div>
      <SurfaceMap surfaces={plan.surfaces} from={plan.surfaces_from} path={plan.surface_map} />
      <Decisions decisions={plan.decisions} />
      <Timeline steps={plan.timeline ?? []} />
    </>
  );
}

// Unsaved is a plan not recorded yet: being made, with how far the
// architect has got, or failed, with why.
function Unsaved({ plan, badge, error }: { plan: PlanView; badge: { label: string; badge: string }; error?: string }) {
  const p = plan.progress;
  return (
    <>
      <div className="flex flex-wrap items-center gap-3">
        <h1 className="m-0 text-2xl font-bold tracking-tight">
          Plan for run {plan.run.id} · {plan.run.epic}
        </h1>
        <span className={cn("rounded-full px-2.5 py-0.5 text-xs font-semibold", badge.badge)}>{badge.label}</span>
      </div>
      {plan.state === "failed" && (
        <p role="alert" className={alert}>
          The plan failed{p ? ` after ${p.planned} of ${p.total} tickets` : ""}: {plan.error ?? "no reason recorded"}. Make a new plan to go on.
        </p>
      )}
      {error && (
        <p role="alert" className={alert}>
          {error}
        </p>
      )}
      {p && plan.state === "planning" && <Progress progress={p} />}
      <Decisions decisions={plan.decisions} />
    </>
  );
}

// RunLink links the run an approved plan started: building, or how it
// ended.
function RunLink({ plan }: { plan: PlanView }) {
  const r = plan.run;
  const text = r.state === "running" ? `Run ${r.id} is building` : `Run ${r.id} is ${r.state}`;
  return (
    <a href={runHref(r.id)} className="font-medium underline">
      {text}
    </a>
  );
}

// Standing says who decided the plan and when, or when it was made.
function Standing({ plan }: { plan: PlanView }) {
  const at = (iso?: string) => (iso ? new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(new Date(iso)) : "");
  let text = `Made ${at(plan.created_at)}`;
  if (plan.state === "approved") text = `Approved by ${plan.approved_by ?? "someone"} ${at(plan.approved_at)}`;
  if (plan.state === "rejected") text = `Rejected by ${plan.rejected_by ?? "someone"}${plan.reject_reason ? `: ${plan.reject_reason}` : ""}`;
  if (plan.state === "superseded") text = `Made ${at(plan.created_at)}. Superseded: ${plan.superseded ?? "a later plan took its place"}`;
  return (
    <Card className="py-3.5">
      <p className="m-0 text-muted">
        {text}
        {plan.run.repo && (
          <>
            {" "}
            · <span className="font-mono">{plan.run.repo}</span>
          </>
        )}
      </p>
    </Card>
  );
}
