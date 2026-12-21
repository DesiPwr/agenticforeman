import { Inbox, Keyboard, LoaderCircle, Menu, Moon, Search, Sun } from "lucide-react";
import type { IntakeDoc, PlanUsage, ServerInfo } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useNow } from "@/pages/resources/useResources";
import type { ApiClient } from "@/api/client";
import { intakeHref, type RunRef } from "@/routes";
import type { Theme } from "@/theme";
import { useOpenTicket, type PanelTicket } from "./TicketPanel";
import type { FormEvent } from "react";

interface Props {
  client: ApiClient; // for the runs search looks a ticket up in
  server?: ServerInfo;
  inbox?: number;
  plan?: PlanUsage | null;
  intakes?: IntakeDoc[];
  theme: Theme;
  onTheme: (t: Theme) => void;
  menuOpen: boolean;
  onMenu: () => void;
  onShortcuts: () => void;
}

// runOf is the newest run on this server holding key, or the latest when
// none is known to, or the runs cannot be read.
async function runOf(client: ApiClient, key: string): Promise<RunRef> {
  try {
    const runs = await client.runs();
    return runs.find((s) => s.keys?.includes(key))?.run.id ?? "latest";
  } catch {
    return "latest";
  }
}

// findTicket is where key is built: the server and newest run Work lists
// it in, across every named server, else this
// server's newest run holding it.
export async function findTicket(client: ApiClient, key: string): Promise<PanelTicket> {
  try {
    const w = await client.work();
    const held = w.tickets.filter((t) => t.key === key).sort((a, b) => b.run - a.run);
    const t = held.find((x) => x.server === "") ?? held[0];
    if (t) return { key, run: t.run, server: t.server };
  } catch {
    // An older server has no Work; this server's runs still answer.
  }
  return { key, run: await runOf(client, key), server: "" };
}

// keyOf is the key typed into search, as the tracker writes keys: upper
// case.
function keyOf(e: FormEvent<HTMLFormElement>): string {
  e.preventDefault();
  return new FormData(e.currentTarget).get("q")?.toString().trim().toUpperCase() ?? "";
}

// TopBar is the mockup's: the server, search, plan usage and the inbox,
// with any intake at work beside them, so what afm is doing is in view.
export function TopBar({ client, server, inbox, plan, intakes, theme, onTheme, menuOpen, onMenu, onShortcuts }: Props) {
  // A ticket searched for opens in the side panel, over the screen in use,
  // in the newest run that holds it on whichever server builds it.
  const open = useOpenTicket();
  const openTicket = (e: FormEvent<HTMLFormElement>) => {
    const key = keyOf(e);
    if (!key) return;
    void findTicket(client, key).then(open);
  };
  return (
    <header className="flex flex-wrap items-center gap-4 bg-bar px-4 py-3 text-bar-ink sm:px-6">
      <Button variant="bar" size="icon" className="md:hidden" aria-label="Menu" aria-expanded={menuOpen} aria-controls="main-menu" onClick={onMenu}>
        <Menu aria-hidden="true" />
      </Button>
      <div className="flex items-center gap-2.5">
        <Logo />
        <span className="text-[17px] font-bold tracking-tight">afm</span>
        {server && <span className="font-mono text-xs text-bar-muted">{server.version}</span>}
      </div>
      {server && <span className="text-[13px] text-bar-muted">{server.name}</span>}
      <OtherServers server={server} />
      <form role="search" className="flex max-w-[420px] min-w-0 flex-[1_1_260px] items-center gap-2 rounded-lg border border-bar-line bg-bar-raised px-3" onSubmit={openTicket}>
        <Search aria-hidden="true" className="size-4 text-bar-muted" />
        <label htmlFor="search" className="sr-only">
          Search tickets
        </label>
        <Input id="search" name="q" type="search" aria-keyshortcuts="/" placeholder="Search a ticket, PR or run" className="text-bar-ink" />
      </form>
      <div className="ml-auto flex items-center gap-3">
        {intakes?.map((d) => (
          <a
            key={d.id}
            href={intakeHref(d.id)}
            aria-label={`Intake ${d.name} v${d.version} ${d.stage}`}
            className="flex items-center gap-2 rounded-lg bg-bar-raised px-3 py-1.5 text-xs text-bar-ink"
          >
            <LoaderCircle aria-hidden="true" className="size-3.5 animate-spin" />
            {d.name} v{d.version}: {d.stage}
          </a>
        ))}
        <PlanBar plan={plan} />
        <InboxLink count={inbox} />
        <Button variant="bar" size="icon" aria-label="Keyboard shortcuts" aria-keyshortcuts="?" onClick={onShortcuts}>
          <Keyboard aria-hidden="true" />
        </Button>
        <Button
          variant="bar"
          size="icon"
          aria-label={theme === "dark" ? "Light theme" : "Dark theme"}
          onClick={() => onTheme(theme === "dark" ? "light" : "dark")}
        >
          {theme === "dark" ? <Sun aria-hidden="true" /> : <Moon aria-hidden="true" />}
        </Button>
      </div>
    </header>
  );
}

// OtherServers links to the operator's other named servers that are up. A
// server's UI signs its own browser in, so a link may land on its sign-in
// page, which names the afm ui command to run.
function OtherServers({ server }: { server?: ServerInfo }) {
  const others = server?.servers ?? [];
  if (others.length === 0) return null;
  return (
    <nav aria-label="Other servers" className="flex items-center gap-2 text-[13px]">
      {others.map((s) => (
        <a key={s.name} href={s.ui} className="rounded-md border border-bar-line px-2 py-0.5 text-bar-muted hover:text-bar-ink">
          {s.name}
        </a>
      ))}
    </nav>
  );
}

// staleAfter is how old a plan usage reading may be before the bar greys
// it: the server reads every ten minutes while asked.
const staleAfter = 30 * 60_000;

function PlanBar({ plan }: { plan?: PlanUsage | null }) {
  const now = useNow();
  if (plan === undefined) return null;
  if (plan === null) return <span className="text-xs text-bar-muted">No plan usage yet</span>;
  const failed = plan.failed && <div className="max-w-[260px] truncate text-[11px] text-bar-muted" title={plan.failed}>Latest read failed: {plan.failed}</div>;
  if (plan.reading) {
    return (
      <div role="group" aria-labelledby="plan-usage-label" className="flex min-w-[190px] flex-col gap-1 text-xs text-bar-muted">
        <span id="plan-usage-label">Plan usage, this week</span>
        <span>Reading plan usage</span>
        {failed}
      </div>
    );
  }
  const pct = Math.round(Math.min(Math.max(plan.weekly, 0), 1) * 100);
  const week = plan.resets_at ?? plan.windows.find((w) => w.name === "seven_day")?.resets_at;
  const age = plan.at ? Math.max(now - new Date(plan.at).getTime(), 0) : undefined;
  const stale = age !== undefined && age > staleAfter;
  return (
    <div
      role="group"
      aria-labelledby="plan-usage-label"
      data-stale={stale || undefined}
      className={`flex min-w-[190px] flex-col gap-1 ${stale ? "opacity-50 grayscale" : ""}`}
    >
      <div className="flex justify-between gap-2 text-xs text-bar-muted">
        <span id="plan-usage-label">Plan usage, this week</span>
        <span className="font-semibold text-bar-ink">{age === undefined ? `${pct}%` : `${pct}%, ${ago(age)}`}</span>
      </div>
      <div
        role="progressbar"
        aria-labelledby="plan-usage-label"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={pct}
        className="h-1.5 overflow-hidden rounded bg-bar-line"
      >
        <div className="h-full bg-usage" style={{ width: `${pct}%` }} />
      </div>
      {week && <div className="text-[11px] text-bar-muted">Resets {resetTime(week)}</div>}
      {failed}
    </div>
  );
}

// ago is how long ago a reading was taken, in its largest unit.
function ago(ms: number): string {
  const mins = Math.floor(ms / 60_000);
  if (mins < 1) return "just now";
  if (mins < 60) return `${mins} min ago`;
  const hours = Math.floor(mins / 60);
  if (hours < 24) return `${hours} h ago`;
  return `${Math.floor(hours / 24)} d ago`;
}

function resetTime(at: string): string {
  return new Intl.DateTimeFormat(undefined, { weekday: "short", hour: "numeric", minute: "2-digit" }).format(new Date(at));
}

function InboxLink({ count }: { count?: number }) {
  const label = count === undefined ? "Waiting on you" : count === 0 ? "Waiting on you, no items" : `Waiting on you, ${count} item${count === 1 ? "" : "s"}`;
  return (
    <a href="#/needs" aria-label={label} className="relative flex size-11 items-center justify-center rounded-[10px] bg-bar-raised text-bar-ink">
      <Inbox aria-hidden="true" className="size-5" />
      {count !== undefined && count > 0 && (
        <span aria-hidden="true" className="absolute top-1.5 right-1.5 flex h-4 min-w-4 items-center justify-center rounded-lg bg-count px-1 text-[10px] font-bold text-[#111827]">
          {count}
        </span>
      )}
    </a>
  );
}

function Logo() {
  return (
    <svg width="26" height="26" viewBox="0 0 24 24" fill="none" stroke="#A5B4FC" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <rect x="3" y="3" width="7" height="7" rx="1.5" />
      <rect x="14" y="3" width="7" height="7" rx="1.5" />
      <rect x="3" y="14" width="7" height="7" rx="1.5" />
      <path d="M14 17.5h7M17.5 14v7" />
    </svg>
  );
}
