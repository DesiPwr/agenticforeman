import { useCallback, useEffect, useState } from "react";
import { ApiError, type ApiClient } from "@/api/client";
import type { EventOptions } from "@/api/events";
import type { IntakeDoc, PlanUsage, ServerInfo } from "@/api/types";
import { useFeedAlerts } from "./alerts";

export type Subscribe = (o: EventOptions) => () => void;

export interface ShellData {
  server?: ServerInfo;
  inbox?: number;
  plan?: PlanUsage | null; // null: the server has no plan usage yet
  intakes?: IntakeDoc[]; // the intakes whose agents are reviewing or drafting
  signedOut: boolean;
}

// intakePoll is how often the shell looks for intakes at work: their
// events are on their own streams, not the run's.
const intakePoll = 15_000;

// planPoll is how often the shell reads plan usage again with no event to
// prompt it: asking is what has the server read it, and the bar's age moves
// on by the minute.
const planPoll = 60_000;

// useShell loads what the top bar shows, and loads the inbox and plan
// usage again on every live event, since any event may change them.
export function useShell(client: ApiClient, subscribe: Subscribe): ShellData {
  const [data, setData] = useState<ShellData>({ signedOut: false });
  const alert = useFeedAlerts();
  const refused = useCallback((err: unknown) => {
    if (err instanceof ApiError && err.status === 401) setData((d) => ({ ...d, signedOut: true }));
  }, []);

  const readPlan = useCallback(() => {
    client
      .resources()
      .then((s) => setData((d) => ({ ...d, plan: s.plan ?? null })))
      .catch((err: unknown) => {
        setData((d) => ({ ...d, plan: null }));
        refused(err);
      });
  }, [client, refused]);

  const readInbox = useCallback(() => {
    client
      .inbox()
      .then((items) => setData((d) => ({ ...d, inbox: items.length })))
      .catch((err: unknown) => {
        // A server with no run yet has nothing in its inbox.
        if (err instanceof ApiError && err.status === 404) setData((d) => ({ ...d, inbox: 0 }));
        refused(err);
      });
  }, [client, refused]);

  // The menu counts the operator feed's items, every server's, as afm
  // inbox lists them; a server with no feed counts its inbox.
  const refresh = useCallback(() => {
    client
      .feed()
      .then((f) => {
        alert(f.items);
        setData((d) => ({ ...d, inbox: f.items.length }));
      })
      .catch((err: unknown) => {
        if (err instanceof ApiError && err.status === 404) readInbox();
        else refused(err);
      });
    readPlan();
  }, [client, refused, readPlan, readInbox, alert]);

  useEffect(() => {
    const t = setInterval(readPlan, planPoll);
    return () => clearInterval(t);
  }, [readPlan]);

  useEffect(() => {
    const look = () =>
      client.intakes().then(
        (docs) => setData((d) => ({ ...d, intakes: docs.filter((x) => x.stage === "reviewing" || x.stage === "drafting") })),
        () => {},
      );
    void look();
    const t = setInterval(() => void look(), intakePoll);
    return () => clearInterval(t);
  }, [client]);

  useEffect(() => {
    client
      .server()
      .then((server) => setData((d) => ({ ...d, server })))
      .catch(refused);
    refresh();
    return subscribe({
      onEvent: refresh,
      onState: (s) => {
        if (s === "signed-out") setData((d) => ({ ...d, signedOut: true }));
      },
    });
  }, [client, subscribe, refresh, refused]);

  return data;
}
