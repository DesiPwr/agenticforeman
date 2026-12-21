import { useState, type FormEvent } from "react";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";

interface Props {
  onApprove: () => void;
  onReject: (reason: string) => void;
  onDismiss: () => void;
  // onSplit, for a plan proposing a foundation, approves it with the
  // split or without it in place of Approve.
  onSplit?: (split: "with" | "without") => void;
}

// Decide is Approve, Reject and Dismiss for a waiting plan. Rejecting asks
// why first, so the reason is kept with the plan; dismissing marks it
// superseded, as a plan nobody means to build.
export function Decide({ onApprove, onReject, onDismiss, onSplit }: Props) {
  const [rejecting, setRejecting] = useState(false);
  const [reason, setReason] = useState("");
  function reject(e: FormEvent) {
    e.preventDefault();
    onReject(reason.trim());
  }
  return (
    <Card className="flex flex-col gap-3">
      <p className="m-0">
        Approve it and its run starts building; reject it and it is never built. Dismiss it to stop it waiting on you: it is kept as
        superseded.
      </p>
      <div className="flex flex-wrap gap-2">
        {onSplit ? (
          <>
            <Button onClick={() => onSplit("with")}>Approve with the foundation</Button>
            <Button variant="ghost" className="border border-line" onClick={() => onSplit("without")}>
              Approve as planned
            </Button>
          </>
        ) : (
          <Button onClick={onApprove}>Approve</Button>
        )}
        {!rejecting && (
          <Button variant="ghost" className="border border-line" onClick={() => setRejecting(true)}>
            Reject
          </Button>
        )}
        <Button variant="ghost" className="border border-line" onClick={onDismiss}>
          Dismiss
        </Button>
      </div>
      {rejecting && (
        <form onSubmit={reject} className="flex flex-col gap-2">
          <label htmlFor="reject-reason" className="font-medium">
            Why reject it? (optional)
          </label>
          <textarea
            id="reject-reason"
            value={reason}
            onChange={(e) => setReason(e.target.value)}
            rows={3}
            className="min-h-20 rounded-lg border border-line bg-card p-2.5 text-ink"
          />
          <div className="flex flex-wrap gap-2">
            <Button type="submit" className="bg-[#9A3412] text-white hover:bg-[#7C2D12]">
              Reject plan
            </Button>
            <Button variant="ghost" className="border border-line" onClick={() => setRejecting(false)}>
              Keep it
            </Button>
          </div>
        </form>
      )}
    </Card>
  );
}
