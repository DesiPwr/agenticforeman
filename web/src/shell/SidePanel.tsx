import { X } from "lucide-react";
import { useEffect, useRef, type ReactNode } from "react";
import { Button } from "@/components/ui/button";

// SidePanel is a panel at the side of the screen in use: what an old page
// showed on its own now opens here, beside the list it came from.
// Escape or Close shuts it and gives focus back to what opened
// it.
export function SidePanel({ label, onClose, children, wide = true }: { label: string; onClose: () => void; children: ReactNode; wide?: boolean }) {
  const close = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    const opener = document.activeElement as HTMLElement | null;
    close.current?.focus();
    return () => opener?.focus?.();
  }, []);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);
  return (
    <aside
      role="dialog"
      aria-label={label}
      className={`fixed inset-y-0 right-0 z-40 flex w-full ${wide ? "max-w-[920px]" : "max-w-[560px]"} flex-col gap-5 overflow-y-auto border-l border-line bg-ground p-5 shadow-2xl`}
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <span className="text-sm font-semibold text-muted">{label}</span>
        <Button ref={close} variant="ghost" size="icon" aria-label={`Close ${label}`} onClick={onClose}>
          <X aria-hidden="true" />
        </Button>
      </div>
      {children}
    </aside>
  );
}
