import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

// Input is shadcn/ui's, at least 40 px high.
export function Input({ className, ...props }: ComponentProps<"input">) {
  return (
    <input
      className={cn(
        "min-h-10 w-full min-w-0 bg-transparent text-sm outline-none placeholder:text-bar-muted disabled:opacity-50",
        className,
      )}
      {...props}
    />
  );
}
