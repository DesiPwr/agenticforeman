import { useEffect, useState } from "react";
import type { FeedAction } from "@/api/types";
import { Button } from "@/components/ui/button";

// Done is an action taken from Needs you, with what it was in words.
export interface Done {
  action: FeedAction;
  what: string;
  undone?: boolean;
  error?: string;
  // settled is how a pending action ended once its window passed: taken,
  // or back when afm could not take it and its item is in the feed again.
  settled?: "taken" | "back";
  // failed is why afm refused it at once, as a merge GitHub's checks hold.
  failed?: string;
}

// UndoBar confirms the last action, with Undo while the server still takes
// it back: until its undo_until passes.
export function UndoBar({ done, onUndo }: { done: Done; onUndo: () => void }) {
  const until = done.action.state === "pending" && done.action.undo_until ? new Date(done.action.undo_until).getTime() : 0;
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!until) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [until]);
  const left = Math.ceil((until - now) / 1000);
  const undoable = !done.undone && !done.settled && left > 0;
  let text = done.action.state === "done" && done.action.result ? done.action.result : done.what;
  if (done.undone) text = `Undone: ${done.what}`;
  if (done.settled === "taken") text = `Done: ${done.what}`;
  if (done.settled === "back") text = `afm could not take it: ${done.what}. It is back in the list; its page says why.`;
  if (done.failed) text = `afm could not take it: ${done.what}: ${done.failed}`;
  return (
    <div
      role="status"
      aria-label="Last action"
      className="sticky bottom-3 z-10 flex flex-wrap items-center justify-between gap-3 rounded-xl bg-bar px-4 py-3 text-bar-ink shadow-lg"
    >
      <span>
        {text}
        {undoable && <span className="text-bar-muted">. Taken in {left} s unless undone.</span>}
        {done.error && <span className="text-bar-muted"> Undo failed: {done.error}</span>}
      </span>
      {undoable && (
        <Button variant="bar" onClick={onUndo}>
          Undo
        </Button>
      )}
    </div>
  );
}
