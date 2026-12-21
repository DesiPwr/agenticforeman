import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

// Card is shadcn/ui's, with docs/ui's border and corners.
export function Card({ className, ...props }: ComponentProps<"div">) {
  return <div className={cn("rounded-[14px] border border-line bg-card p-5 text-ink", className)} {...props} />;
}
