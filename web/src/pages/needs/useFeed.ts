import { useCallback, useEffect, useState } from "react";
import { ApiError, type ApiClient } from "@/api/client";
import type { Feed } from "@/api/types";
import type { Subscribe } from "@/shell/useShell";

// feedPoll is how often the feed is read with no event to prompt it: other
// servers' items change without an event on this server's stream.
const feedPoll = 15_000;

export interface FeedState {
  feed?: Feed;
  error?: string;
  // missing says the server has no operator feed.
  missing?: boolean;
  reload: () => Promise<void>;
}

// useFeed reads the operator feed, again on every live event and every
// feedPoll.
export function useFeed(client: ApiClient, subscribe: Subscribe): FeedState {
  const [data, setData] = useState<{ feed?: Feed; error?: string; missing?: boolean }>({});
  const reload = useCallback(
    () =>
      client.feed().then(
        (feed) => setData({ feed }),
        (err: unknown) => {
          // A signed-out browser is the shell's to say; a server with no
          // feed is an older one, and its Inbox lists what waits.
          if (err instanceof ApiError && err.status === 401) return;
          if (err instanceof ApiError && err.status === 404) return setData({ missing: true });
          setData((d) => ({ ...d, error: err instanceof Error ? err.message : String(err) }));
        },
      ),
    [client],
  );
  useEffect(() => {
    void reload();
    const t = setInterval(() => void reload(), feedPoll);
    const stop = subscribe({ onEvent: () => void reload() });
    return () => {
      clearInterval(t);
      stop();
    };
  }, [subscribe, reload]);
  return { ...data, reload };
}
