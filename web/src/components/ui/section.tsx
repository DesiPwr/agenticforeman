import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

// Section is one card of a page, named by its heading so a screen reader
// lists it as a region.
export function Section({ id, title, className, children }: { id: string; title: string; className?: string; children: ReactNode }) {
  return (
    <section aria-labelledby={id} className={cn("min-w-0 overflow-hidden rounded-[14px] border border-line bg-card", className)}>
      <h2 id={id} className="m-0 border-b border-line px-4.5 py-3.5 text-[15px] font-semibold">
        {title}
      </h2>
      {children}
    </section>
  );
}
