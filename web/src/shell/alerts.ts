import { useCallback, useEffect, useRef } from "react";
import type { FeedItem } from "@/api/types";

type Notifier = { new (title: string, o?: NotificationOptions): unknown; permission: NotificationPermission; requestPermission: () => Promise<NotificationPermission> };

export const notifier = () => (globalThis as { Notification?: Notifier }).Notification;

const itemKey = (it: FeedItem) => `${it.server}/${it.id}`;

// useFeedAlerts counts what waits on the person in the page title, on
// every screen, and raises a browser notification for each feed item new
// since the last read, when the person allowed it (once Home's).
// What waits when the page opens raises nothing.
export function useFeedAlerts(): (items: FeedItem[]) => void {
  const seen = useRef<Set<string> | undefined>(undefined);
  useEffect(
    () => () => {
      document.title = "afm";
    },
    [],
  );
  return useCallback((items: FeedItem[]) => {
    document.title = items.length > 0 ? `(${items.length}) afm` : "afm";
    const before = seen.current;
    seen.current = new Set(items.map(itemKey));
    const N = notifier();
    if (!before || !N || N.permission !== "granted") return;
    for (const it of items) {
      if (!before.has(itemKey(it))) new N("afm needs you", { body: it.title });
    }
  }, []);
}
