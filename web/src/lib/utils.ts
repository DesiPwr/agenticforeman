import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";

// cn joins class names, the later Tailwind class winning a clash.
export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}
