import type { ApprovalWait, NeedItem, NeedsMe } from "@/api/types";
import { draftsHref, planHref, ticketHref } from "@/routes";

// Of is the epic a list of what needs the person belongs to.
export interface Of {
  epic: string;
  followed: boolean;
}

// needLabel says what an item asks of the person, as its link reads.
export function needLabel(it: NeedItem): string {
  switch (it.kind) {
    case "question":
      return `Answer: ${it.text}`;
    case "approve":
      return `Approve: ${it.text}`;
    case "plan":
      return `Approve the plan: ${it.text}`;
    case "merge":
      return `Merge ${it.ticket ?? ""}: ${it.text}`;
    case "review":
      return `Review ${it.ticket ?? ""}: ${it.text}`;
    case "held":
      return `Held ${it.ticket ?? ""}: ${it.text}`;
    case "qa":
      return `QA sent back ${it.ticket ?? ""}`;
  }
  return it.text;
}

// needHref is where the person does what an item asks: a run's
// question and a merge in Needs you, the epic's drafts in Needs you's
// Review drafts panel, a plan in Needs you's plan panel, and a held or sent
// back ticket in its side panel. One waiting on review links to the pull
// request, where a reviewer acts.
export function needHref(it: NeedItem, of: Of): string {
  const ticket = it.ticket ? ticketHref(it.ticket, it.run ?? "latest") : "#/needs";
  switch (it.kind) {
    case "question":
      return "#/needs";
    case "approve":
      return draftsHref(of.epic);
    case "plan":
      return it.run ? planHref(it.run) : "#/needs";
    case "merge":
    case "review":
      return it.url ?? ticket;
  }
  return ticket;
}

// approvalLabel says what approving a pull request unblocks.
export function approvalLabel(a: ApprovalWait): string {
  const unblocks = a.unblocks === 0 ? "no other ticket" : a.unblocks === 1 ? "1 ticket" : `${a.unblocks} tickets`;
  return `Approve ${a.ticket} #${a.pr}: unblocks ${unblocks}`;
}

// ApprovalsList is an epic's pull requests waiting only on approval, in
// merge-line order, each linking to the pull request where it is approved.
export function ApprovalsList({ approvals }: { approvals: ApprovalWait[] }) {
  return (
    <ul aria-label="Waiting on approval" className="m-0 flex list-none flex-col gap-1 p-0 text-sm">
      {approvals.map((a) => (
        <li key={`${a.run}-${a.ticket}`}>
          <a href={a.url}>{approvalLabel(a)}</a>
        </li>
      ))}
    </ul>
  );
}

// NeedsMeList is what an epic waits on the person for, one link each, and
// what could not be read.
export function NeedsMeList({ needs, of }: { needs: NeedsMe; of: Of }) {
  return (
    <>
      {needs.items.length === 0 ? (
        <p className="m-0 text-sm text-muted">Nothing waits on you.</p>
      ) : (
        <ul aria-label="Needs me" className="m-0 flex list-none flex-col gap-1 p-0 text-sm">
          {needs.items.map((it, i) => (
            <li key={`${it.kind}-${it.decision ?? it.ticket ?? it.run ?? i}`}>
              <a href={needHref(it, of)}>{needLabel(it)}</a>
            </li>
          ))}
        </ul>
      )}
      {needs.problem && <p className="m-0 text-sm text-[#9A3412]">{needs.problem}</p>}
    </>
  );
}
