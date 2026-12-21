import { useCallback, useEffect, useMemo, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { NeedItem, ServerInfo } from "@/api/types";
import { EpicPage } from "@/pages/intake/EpicPage";
import { IntakeDetail } from "@/pages/intake/IntakeDetail";
import { PlanPage } from "@/pages/plan/PlanPage";
import { draftsHref, needsHref, type Route } from "@/routes";
import { notifier } from "@/shell/alerts";
import { SidePanel } from "@/shell/SidePanel";
import type { Subscribe } from "@/shell/useShell";

// useOnServer is the client and event stream of the server holding what a
// panel shows: this one's for none, another's through this one otherwise.
export function useOnServer(client: ApiClient, events: Subscribe, server?: string) {
  const on = useMemo(() => (server ? client.on(server) : client), [client, server]);
  const stream = useCallback<Subscribe>((o) => events({ ...o, ...(server ? { server } : {}) }), [events, server]);
  return { on, stream };
}

const close = () => {
  window.location.hash = needsHref();
};

// NeedsPanels is what Needs you opens beside its items, from its address:
// a run's full plan to approve (feature 9), a version's drafts and changed
// clauses (17), or an epic's drafts to review (15), on whichever server
// holds them.
export function NeedsPanels({ client, events, route }: { client: ApiClient; events: Subscribe; route: Route }) {
  const { on, stream } = useOnServer(client, events, route.server);
  const where = route.server ? ` on ${route.server}` : "";
  const key = `${route.server ?? ""}/${route.plan ?? route.intake ?? route.drafts ?? ""}`;
  if (route.plan) {
    return (
      <SidePanel label={`Run ${route.plan}'s plan${where}`} onClose={close}>
        <PlanPage key={key} client={on} run={route.plan} />
      </SidePanel>
    );
  }
  if (route.intake) {
    return (
      <SidePanel label={`Intake ${route.intake}${where}`} onClose={close}>
        <IntakeDetail key={key} client={on} events={stream} id={route.intake} />
      </SidePanel>
    );
  }
  if (route.drafts) {
    return (
      <SidePanel label={`Drafts of ${route.drafts}${where}`} onClose={close}>
        <EpicPage key={key} client={on} events={stream} epicKey={route.drafts} part="drafts" />
      </SidePanel>
    );
  }
  return null;
}

// NotifyButton offers browser notifications of new items while the person
// has not decided on them; afm asks the browser only when they click.
export function NotifyButton() {
  const N = notifier();
  const [asked, setAsked] = useState(false);
  if (!N || N.permission !== "default" || asked) return null;
  return (
    <button
      type="button"
      className="self-start rounded-full border border-line px-3 py-1 text-sm"
      onClick={() => {
        setAsked(true);
        void N.requestPermission();
      }}
    >
      Notify me when something needs me
    </button>
  );
}

// DraftItem is an epic whose drafts and changes wait for approval, which
// the operator feed does not list.
export interface DraftItem {
  server: string;
  epic: string;
  name?: string;
  need: NeedItem;
}

// useDraftItems reads each server's epics for drafts and changes waiting
// for approval; a server that does not answer is left out, as the feed
// already says it is down. They are read again whenever tick changes, as
// the feed does on every event.
export function useDraftItems(client: ApiClient, server: ServerInfo | undefined, tick: unknown): DraftItem[] {
  const [items, setItems] = useState<DraftItem[]>([]);
  const others = useMemo(() => (server?.servers ?? []).map((s) => s.name).join("\n"), [server]);
  useEffect(() => {
    let live = true;
    const names = ["", ...others.split("\n").filter(Boolean)];
    const read = names.map(async (name): Promise<DraftItem[]> => {
      try {
        const h = await (name ? client.on(name) : client).home();
        return h.epics.flatMap((e) =>
          e.needs_me.items.filter((n) => n.kind === "approve").map((need) => ({ server: name, epic: e.epic, name: e.name, need })),
        );
      } catch {
        return [];
      }
    });
    void Promise.all(read).then((all) => {
      if (live) setItems(all.flat());
    });
    return () => {
      live = false;
    };
  }, [client, others, tick]);
  return items;
}

// DraftItems are the Review drafts items; each opens the epic's drafts
// and changes beside the list, to edit and approve in place.
export function DraftItems({ items }: { items: DraftItem[] }) {
  if (items.length === 0) return null;
  return (
    <ul aria-label="Drafts to review" className="m-0 flex list-none flex-col gap-3 p-0">
      {items.map((d) => (
        <li key={`${d.server}/${d.epic}`} className="overflow-hidden rounded-[14px] border border-line bg-card">
          <a href={draftsHref(d.epic, d.server || undefined)} className="flex w-full flex-col gap-1 px-4 py-3 text-left no-underline hover:bg-accent-soft">
            <span className="text-[15px] font-semibold text-ink">Review drafts: {d.name || d.epic}</span>
            <span className="text-sm text-muted">{d.need.text}</span>
            <span className="flex flex-wrap gap-x-3 text-xs text-muted">
              <span className="rounded bg-accent-soft px-1.5 font-semibold text-accent-ink">Drafts</span>
              <span>{d.epic}</span>
              {d.server && <span>{d.server}</span>}
            </span>
          </a>
        </li>
      ))}
    </ul>
  );
}
