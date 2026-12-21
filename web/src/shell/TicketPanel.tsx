import { X } from "lucide-react";
import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import type { ApiClient } from "@/api/client";
import { Button } from "@/components/ui/button";
import { TicketPage } from "@/pages/ticket/TicketPage";
import { workHref, type RunRef, type Route } from "@/routes";
import type { Subscribe } from "./useShell";

// PanelTicket is a ticket to open in the side panel: its key, run and the
// server that holds it ("" this one).
export interface PanelTicket {
  key: string;
  run: RunRef;
  server: string;
}

const PanelContext = createContext<(t: PanelTicket) => void>(() => undefined);

// useOpenTicket opens a ticket in the side panel, from any screen inside
// TicketPanelHost; outside one it does nothing.
export const useOpenTicket = () => useContext(PanelContext);

// TicketPanelHost lets every screen inside it open a ticket in a panel at
// the side, with everything the old ticket page had, read from the server
// holding it. An address naming a ticket (#/work?ticket=<key>, where the old
// #/tickets/<key> lands) opens it too; closing it leaves that address.
export function TicketPanelHost({ client, events, route = {}, children }: { client: ApiClient; events: Subscribe; route?: Partial<Route>; children: ReactNode }) {
  const [picked, setOpen] = useState<PanelTicket>();
  const { ticket, run, server } = route;
  // A ticket opened from a screen shows over the one the address names.
  const open = picked ?? (ticket ? { key: ticket, run: run ?? "latest", server: server ?? "" } : undefined);
  const close = useCallback(() => {
    setOpen(undefined);
    if (ticket) window.location.hash = workHref({ run, server });
  }, [ticket, run, server]);
  return (
    <PanelContext.Provider value={setOpen}>
      {children}
      {open && <TicketPanel key={`${open.server}/${open.key}@${open.run}`} client={client} events={events} ticket={open} onClose={close} />}
    </PanelContext.Provider>
  );
}

function TicketPanel({ client, events, ticket, onClose }: { client: ApiClient; events: Subscribe; ticket: PanelTicket; onClose: () => void }) {
  const { key, run, server } = ticket;
  const on = useMemo(() => (server ? client.on(server) : client), [client, server]);
  // The panel's stream is the holding server's, through this one.
  const stream = useCallback<Subscribe>((o) => events({ ...o, server }), [events, server]);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);
  const where = server ? ` on ${server}` : "";
  return (
    <aside
      role="dialog"
      aria-label={`Ticket ${key}`}
      className="fixed inset-y-0 right-0 z-50 flex w-full max-w-[920px] flex-col gap-5 overflow-y-auto border-l border-line bg-ground p-5 shadow-2xl"
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <span className="text-sm text-muted">
          {key}
          {where}
          {run !== "latest" && `, run ${run}`}
        </span>
        <Button variant="ghost" size="icon" aria-label="Close the ticket" onClick={onClose}>
          <X aria-hidden="true" />
        </Button>
      </div>
      <TicketPage client={on} events={stream} route={{ key, run }} />
    </aside>
  );
}
