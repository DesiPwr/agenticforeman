import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

// Select is a real <select> with its label above it, at least 40 px high.
export function Select({ id, label, className, ...props }: ComponentProps<"select"> & { id: string; label: string }) {
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <label htmlFor={id} className="text-[13px] font-medium">
        {label}
      </label>
      <select id={id} className={cn("min-h-10 rounded-lg border border-line bg-card px-3 text-sm text-ink", className)} {...props} />
    </div>
  );
}
