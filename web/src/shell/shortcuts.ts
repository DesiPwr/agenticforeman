import { useEffect } from "react";
import { href, pages } from "@/routes";

// goKeys are the second keys of the "g" shortcuts, by page.
export const goKeys: Record<(typeof pages)[number]["slug"], string> = {
  needs: "n",
  work: "w",
  setup: "s",
};

// shortcuts are what the ? dialog lists, in its order. keys is as
// aria-keyshortcuts writes it.
export const shortcuts = [
  { keys: "/", what: "Focus search" },
  ...pages.map((p) => ({ keys: `g ${goKeys[p.slug]}`, what: `Go to ${p.label}` })),
  { keys: "?", what: "Show these shortcuts" },
];

// How long after g the second key still counts.
const chordMs = 1500;

// typing is whether a key lands in a field, where it is text and never a
// shortcut.
function typing(t: EventTarget | null): boolean {
  if (!(t instanceof HTMLElement)) return false;
  return t.isContentEditable || t.closest("input, textarea, select, [contenteditable='true']") !== null;
}

// useShortcuts runs the shortcuts while enabled: / focuses search, g and a
// page's key opens it, ? calls onHelp. Keys with Ctrl, Alt or Meta stay the
// browser's.
export function useShortcuts(enabled: boolean, onHelp: () => void) {
  useEffect(() => {
    if (!enabled) return;
    let g = 0;
    const on = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.ctrlKey || e.altKey || e.metaKey || typing(e.target)) return;
      const chord = Date.now() - g < chordMs;
      g = 0;
      if (chord) {
        const page = pages.find((p) => goKeys[p.slug] === e.key);
        if (!page) return;
        e.preventDefault();
        window.location.hash = href(page);
        return;
      }
      if (e.key === "g") {
        g = Date.now();
      } else if (e.key === "/") {
        e.preventDefault();
        document.getElementById("search")?.focus();
      } else if (e.key === "?") {
        e.preventDefault();
        onHelp();
      }
    };
    document.addEventListener("keydown", on);
    return () => document.removeEventListener("keydown", on);
  }, [enabled, onHelp]);
}
