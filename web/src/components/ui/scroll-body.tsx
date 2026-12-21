import { useLayoutEffect, useRef, type ComponentProps } from "react";
import { cn } from "@/lib/utils";

type Props = ComponentProps<"div"> & {
  label: string; // names the body, as a keyboard user lands on it
  // newest is the end new items arrive at; a list kept in another order,
  // such as by severity, leaves it out and the browser keeps the place.
  newest?: "top" | "bottom";
  maxHeight: number; // in px
};

// slack is how near the newest end, in px, still counts as at it, as a
// browser's scroll position can stop a fraction short.
const slack = 4;

function atNewest(el: HTMLElement, newest: Props["newest"]): boolean {
  if (newest === "top") return el.scrollTop <= slack;
  if (newest === "bottom") return el.scrollHeight - el.scrollTop - el.clientHeight <= slack;
  return false;
}

// ScrollBody is a card's body that scrolls inside the card once it is
// taller than maxHeight, so a long list never grows the page and the card's
// heading, outside it, stays in view. It is focusable, so arrow
// keys and Page Down scroll it. While the person is at the newest end it
// stays there as items arrive; scrolled away, it keeps their place.
export function ScrollBody({ label, newest, maxHeight, className, style, onScroll, ...props }: Props) {
  const ref = useRef<HTMLDivElement>(null);
  // last is the body as the previous render left it.
  const last = useRef({ height: 0, pinned: true });

  // Runs after every render, as any render may have added items.
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const grew = el.scrollHeight - last.current.height;
    if (newest === "bottom" && last.current.pinned) el.scrollTop = el.scrollHeight;
    // Items added at the top push the person's place down by their height;
    // scrolling by as much keeps what they were reading where it was.
    if (newest === "top" && !last.current.pinned && grew > 0) el.scrollTop += grew;
    last.current = { height: el.scrollHeight, pinned: atNewest(el, newest) };
  });

  return (
    <div
      ref={ref}
      role="region"
      aria-label={label}
      tabIndex={0}
      data-scroll-body=""
      className={cn("focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent", className)}
      // overflow-anchor is off when this keeps the place itself; a
      // browser's own anchoring would move it twice.
      style={{ maxHeight: `${maxHeight}px`, overflowY: "auto", overflowAnchor: newest ? "none" : undefined, ...style }}
      onScroll={(e) => {
        last.current = { height: e.currentTarget.scrollHeight, pinned: atNewest(e.currentTarget, newest) };
        onScroll?.(e);
      }}
      {...props}
    />
  );
}
