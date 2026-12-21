import { cn } from "@/lib/utils";
import { href, pages, type Page } from "@/routes";
import { goKeys } from "@/shell/shortcuts";

interface Props {
  current: Page;
  inbox?: number;
  open: boolean;
  onPick: () => void;
}

// SideNav is the mockup's side menu. At phone width it is hidden until the
// top bar's Menu button opens it.
export function SideNav({ current, inbox, open, onPick }: Props) {
  return (
    <nav
      id="main-menu"
      aria-label="Main"
      className={cn("w-full flex-col gap-0.5 px-3 py-5 md:flex md:max-w-[232px] md:flex-[1_1_200px]", open ? "flex" : "hidden")}
    >
      {pages.map((p) => {
        const active = p.slug === current.slug;
        // Needs you counts the operator feed's items on every screen.
        const counted = p.slug === "needs" && inbox !== undefined && inbox > 0;
        return (
          <a
            key={p.slug}
            href={href(p)}
            aria-label={counted ? `${p.label}, ${inbox} item${inbox === 1 ? "" : "s"}` : undefined}
            aria-current={active ? "page" : undefined}
            aria-keyshortcuts={`g ${goKeys[p.slug]}`}
            onClick={onPick}
            className={cn(
              "flex min-h-10 items-center justify-between rounded-lg px-3 text-sm no-underline",
              active ? "bg-accent-soft font-semibold text-accent-ink" : "text-muted hover:bg-accent-soft hover:text-ink",
            )}
          >
            <span>{p.label}</span>
            {counted && (
              <span aria-hidden="true" className="rounded-[10px] bg-[#FFEDD5] px-2 py-px text-[11px] font-semibold text-[#9A3412]">
                {inbox}
              </span>
            )}
          </a>
        );
      })}
    </nav>
  );
}
