import { useEffect, useId, useRef, type KeyboardEvent } from "react";
import { Button } from "@/components/ui/button";
import { shortcuts } from "@/shell/shortcuts";

// ShortcutsDialog lists the keyboard shortcuts as text, so a screen reader
// reads each one with what it does. Focus moves to Close on open, stays in
// the dialog, and goes back to where it was on close.
export function ShortcutsDialog({ onClose }: { onClose: () => void }) {
  const id = useId();
  const close = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    const back = document.activeElement;
    close.current?.focus();
    return () => {
      if (back instanceof HTMLElement) back.focus();
    };
  }, []);
  // Close is the dialog's one control, so Tab keeps focus on it.
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.key === "Escape") onClose();
    if (e.key === "Tab") e.preventDefault();
  };
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-[#0F172A]/50 p-4" onClick={onClose}>
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={`${id}-title`}
        onKeyDown={onKeyDown}
        onClick={(e) => e.stopPropagation()}
        className="flex w-full max-w-[400px] flex-col gap-4 rounded-[14px] border border-line bg-card p-5 text-ink"
      >
        <h2 id={`${id}-title`} className="m-0 text-[17px] font-semibold">
          Keyboard shortcuts
        </h2>
        <dl className="m-0 flex flex-col gap-2">
          {shortcuts.map((s) => (
            <div key={s.keys} className="flex items-center justify-between gap-4">
              <dt className="flex gap-1">
                {s.keys.split(" ").map((k, i) => (
                  <kbd key={i} className="rounded-md border border-line bg-ground px-2 py-0.5 font-mono text-[13px]">
                    {k}
                  </kbd>
                ))}
              </dt>
              <dd className="m-0 text-sm text-muted">{s.what}</dd>
            </div>
          ))}
        </dl>
        <p className="m-0 text-xs text-muted">Shortcuts are off while you type in a field.</p>
        <Button ref={close} variant="ghost" className="self-end border border-line" onClick={onClose}>
          Close
        </Button>
      </div>
    </div>
  );
}
