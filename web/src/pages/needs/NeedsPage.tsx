import { useEffect, useRef, useState } from "react";
import type { ApiClient } from "@/api/client";
import { mergeAhead } from "@/api/mergeAhead";
import type { FeedAction, FeedItem, FeedMerge, FeedOption, ServerInfo } from "@/api/types";
import { Section } from "@/components/ui/section";
import { cn } from "@/lib/utils";
import { useNow } from "@/pages/resources/useResources";
import { planHref, type Route } from "@/routes";
import type { Subscribe } from "@/shell/useShell";
import { aheadId, optionsOf } from "./ahead";
import { headingOf, isLocal, keyOf, kindLabel, plural, serverLabel, waited } from "./format";
import { ItemDetail } from "./ItemDetail";
import { DraftItems, NeedsPanels, NotifyButton, useDraftItems } from "./Panels";
import { StartMore, StartWork } from "./StartWork";
import { UndoBar, type Done } from "./UndoBar";
import { useFeed } from "./useFeed";

// settleMs is how long after an undo window the feed is read for whether
// the action was taken: the server takes it as the window ends.
const settleMs = 1500;

interface Props {
  client: ApiClient;
  events: Subscribe;
  server?: ServerInfo;
  // route names a plan, intake or epic's drafts to open beside the items.
  route?: Route;
}

// NeedsPage is Needs you: every item of the operator feed, each
// opened and acted on in place, the last action with Undo, what merges on
// its own, and + Start work. It renders the feed as it comes and works
// nothing out itself.
export function NeedsPage({ client, events, server, route }: Props) {
  const { feed, error, missing, reload } = useFeed(client, events);
  const drafts = useDraftItems(client, server, feed);
  const now = useNow();
  const own = server?.server;
  const [only, setOnly] = useState<string>();
  const [open, setOpen] = useState<string>();
  const [done, setDone] = useState<Done>();
  const buttons = useRef(new Map<string, HTMLButtonElement>());

  const servers = serverNames(feed?.items ?? [], server);
  const items = (feed?.items ?? []).filter((it) => only === undefined || (it.server === "" ? own ?? "" : it.server) === only);
  const shownDrafts = drafts.filter((d) => only === undefined || (d.server === "" ? own ?? "" : d.server) === only);
  const remoteUi = (name: string) => server?.servers?.find((s) => s.name === name)?.ui;

  // Once a pending action's window passes, the server takes it; one it
  // cannot take puts its item back in the feed, which is the only sign the
  // feed gives, so the bar says which happened.
  useEffect(() => {
    if (!done || done.undone || done.settled || done.action.state !== "pending" || !done.action.undo_until) return;
    const { action } = done;
    const wait = Math.max(new Date(action.undo_until ?? 0).getTime() - Date.now(), 0) + settleMs;
    const t = setTimeout(() => {
      client.feed().then(
        (f) => {
          const back = f.items.some((it) => it.server === action.server && it.id === action.item);
          setDone((d) => (d?.action.id === action.id && !d.undone ? { ...d, settled: back ? "back" : "taken" } : d));
          void reload();
        },
        () => {},
      );
    }, wait);
    return () => clearTimeout(t);
  }, [done, client, reload]);

  // take sends an option: through the feed, or, for Merge ahead of order,
  // which the frozen feed does not offer, through the ticket's own merge.
  async function take(it: FeedItem, o: FeedOption, text: string): Promise<FeedAction> {
    if (o.id !== aheadId || !it.ticket || !it.run) {
      return client.feedAct({ server: it.server, item: it.id, option: o.id, ...(text ? { text } : {}) });
    }
    const r = await mergeAhead(it.ticket, it.run, text);
    const result = `Merged ${r.ticket}'s pull request #${r.pr} ahead of its order`;
    return { id: `${aheadId}:${it.id}`, server: it.server, item: it.id, option: o.id, state: "done", result };
  }

  // act takes an option and moves on to the next item, whether afm took it
  // or refused it: the bar then says which, with the server's reason, so a
  // refused merge says why where every other action says how it went.
  async function act(it: FeedItem, o: FeedOption, text: string): Promise<string | undefined> {
    const what = `${o.label}: ${it.title}`;
    let action: FeedAction;
    try {
      action = await take(it, o, text);
    } catch (err) {
      const reason = err instanceof Error ? err.message : String(err);
      action = { id: `refused:${it.id}`, server: it.server, item: it.id, option: o.id, state: "failed", result: reason };
    }
    setDone(action.state === "failed" ? { action, what, failed: action.result || `${o.label} failed` } : { action, what });
    const next = items[items.indexOf(it) + 1];
    setOpen(next && keyOf(next));
    await reload();
    if (next) buttons.current.get(keyOf(next))?.focus();
    return undefined;
  }

  async function undo() {
    if (!done) return;
    try {
      await client.feedUndo(done.action.server, done.action.id);
      setDone({ ...done, undone: true });
    } catch (err) {
      setDone({ ...done, error: err instanceof Error ? err.message : String(err) });
    }
    await reload();
  }

  return (
    <>
      <h1 className="m-0 text-[22px] font-bold tracking-tight">{feed ? headingOf(items.length) : "Needs you"}</h1>
      <NotifyButton />
      {servers.length > 1 && <ServerButtons names={servers} own={own} only={only} onPick={setOnly} />}
      {error && (
        <p role="alert" className="m-0 rounded-lg border border-[#FED7AA] bg-[#FFEDD5] p-3 text-[#9A3412]">
          The feed could not be read: {error}
        </p>
      )}
      {missing && <p className="m-0 text-muted">This server has no operator feed yet: afm inbox at the command line lists what waits on you.</p>}
      {feed && items.length === 0 && shownDrafts.length === 0 && (
        <p className="m-0 text-muted">Nothing needs you. You can close this tab: afm carries on, and the menu counts anything new.</p>
      )}
      {items.length > 0 && (
        <ul aria-label="Waiting on you" className="m-0 flex list-none flex-col gap-3 p-0">
          {items.map((it) => {
            const key = keyOf(it);
            const expanded = open === key;
            return (
              <li key={key} className="overflow-hidden rounded-[14px] border border-line bg-card">
                <button
                  type="button"
                  ref={(el) => {
                    if (el) buttons.current.set(key, el);
                    else buttons.current.delete(key);
                  }}
                  aria-expanded={expanded}
                  onClick={() => setOpen(expanded ? undefined : key)}
                  className="flex w-full flex-col gap-1 px-4 py-3 text-left hover:bg-accent-soft focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent"
                >
                  <span className="text-[15px] font-semibold text-ink">{it.title}</span>
                  <span className="text-sm text-muted">{it.why}</span>
                  <ItemFacts it={it} own={own} now={now} />
                </button>
                {expanded && (
                  <ItemDetail
                    item={it}
                    options={optionsOf(it, isLocal(it, own))}
                    client={client}
                    local={isLocal(it, own)}
                    remoteUi={remoteUi(it.server)}
                    act={(o, text) => act(it, o, text)}
                    onPlan={() => {
                      if (it.run) window.location.hash = planHref(it.run, isLocal(it, own) ? undefined : it.server);
                    }}
                  />
                )}
              </li>
            );
          })}
        </ul>
      )}
      <DraftItems items={shownDrafts} />
      {feed && <Merging merging={feed.merging} items={feed.items} />}
      {feed && feed.resolved.length > 0 && (
        <Section id="needs-resolved" title="afm took care of">
          <ul className="m-0 flex list-none flex-col gap-1 p-4 text-sm">
            {feed.resolved.map((n, i) => (
              <li key={`${n.server}/${n.kind}/${n.ticket ?? ""}/${i}`} className="flex flex-wrap gap-x-3">
                {n.ticket && <span className="font-mono font-semibold">{n.ticket}</span>}
                <span>{n.text}</span>
                {n.server && <span className="text-muted">{n.server}</span>}
              </li>
            ))}
          </ul>
        </Section>
      )}
      <Section id="needs-start" title="+ Start work">
        <div className="flex flex-col gap-4 p-4">
          <StartWork own={own} onStarted={() => void reload()} />
          <StartMore client={client} onStarted={() => void reload()} />
        </div>
      </Section>
      {done && <UndoBar done={done} onUndo={() => void undo()} />}
      {route && <NeedsPanels client={client} events={events} route={route} />}
    </>
  );
}

// ItemFacts are an item's kind, what it unblocks, how long it has waited
// and its server, on one wrapping line.
function ItemFacts({ it, own, now }: { it: FeedItem; own?: string; now: number }) {
  const facts = [
    kindLabel(it.kind),
    it.unblocks > 0 ? `Unblocks ${plural(it.unblocks, "ticket", "tickets")}` : "Unblocks no ticket",
    waited(it.since, now),
    serverLabel(it.server, own),
  ].filter(Boolean);
  return (
    <span className="flex flex-wrap gap-x-3 gap-y-1 text-xs text-muted">
      {facts.map((f, i) => (
        <span key={i} className={cn(i === 0 && "rounded bg-accent-soft px-1.5 font-semibold text-accent-ink")}>
          {f}
        </span>
      ))}
    </span>
  );
}

// serverNames are the servers whose items can be shown: this one, each
// other named server that is up, and each with an item in the feed (a
// server that is down raises one).
function serverNames(items: FeedItem[], server?: ServerInfo): string[] {
  const own = server?.server ?? "";
  const names = [own, ...(server?.servers ?? []).map((s) => s.name), ...items.map((it) => (it.server === "" ? own : it.server))];
  return [...new Set(names)];
}

function ServerButtons({ names, own, only, onPick }: { names: string[]; own?: string; only?: string; onPick: (s?: string) => void }) {
  const pill = (pressed: boolean) =>
    cn(
      "min-h-10 rounded-lg border px-3 text-sm focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent",
      pressed ? "border-accent bg-accent-soft font-semibold text-accent-ink" : "border-line text-ink",
    );
  return (
    <div role="group" aria-label="Servers" className="flex flex-wrap gap-2">
      <button type="button" aria-pressed={only === undefined} className={pill(only === undefined)} onClick={() => onPick(undefined)}>
        All servers
      </button>
      {names.map((n) => (
        <button key={n} type="button" aria-pressed={only === n} className={pill(only === n)} onClick={() => onPick(n)}>
          {serverLabel(n, own)}
        </button>
      ))}
    </div>
  );
}

const waitLabels: Record<string, string> = { ready: "Ready", approval: "Waits for approval", ci: "Waits for CI", order: "Waits its turn" };

// Merging is what merges with no one acting: each pull request and why it
// still waits. afm never merges on its own, so a ready one is a Merge item
// above, with a confirm, rather than listed here.
function Merging({ merging, items }: { merging: FeedMerge[]; items: FeedItem[] }) {
  const isItem = (m: FeedMerge) => m.waits === "ready" && items.some((it) => it.kind === "merge" && it.server === m.server && it.ticket === m.ticket);
  const rows = merging.filter((m) => !isItem(m));
  return (
    <Section id="needs-merging" title="Merging on their own">
      <div className="flex flex-col gap-3 p-4">
        <p className="m-0 text-sm text-muted">afm never merges on its own: a ready pull request waits above as a Merge item, with a confirm.</p>
        {rows.length === 0 ? (
          <p className="m-0 text-sm text-muted">No other pull request is on its way.</p>
        ) : (
          <ul className="m-0 flex list-none flex-col gap-2 p-0">
            {rows.map((m) => (
              <li key={`${m.server}/${m.run ?? 0}/${m.ticket ?? ""}/${m.pr ?? 0}`} className="flex flex-wrap gap-x-3 text-sm">
                <span className="font-mono font-semibold">{m.ticket}</span>
                {m.pr !== undefined && (m.url ? <a href={m.url}>#{m.pr}</a> : <span>#{m.pr}</span>)}
                <span className="font-semibold">{waitLabels[m.waits] ?? m.waits}</span>
                <span className="text-muted">{m.why}</span>
                {m.server && <span className="text-muted">{m.server}</span>}
              </li>
            ))}
          </ul>
        )}
      </div>
    </Section>
  );
}
