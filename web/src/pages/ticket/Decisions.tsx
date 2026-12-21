import { useEffect, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { PersonDecision } from "@/api/types";
import { Card } from "@/components/ui/card";
import { DecisionCard } from "@/pages/decisions/DecisionCard";
import type { Subscribe } from "@/shell/useShell";

// HeldFor is each decision that holds the ticket: the one it waits for
// while open, then who answered it and what afm did with the answer. A
// server that cannot list them shows none.
export function HeldFor({ client, events, ticket }: { client: ApiClient; events: Subscribe; ticket: string }) {
  const [held, setHeld] = useState<PersonDecision[]>([]);
  useEffect(() => {
    let live = true;
    client.ticketDecisions(ticket).then(
      (ds) => live && setHeld(ds.filter((d) => d.hold.includes(ticket))),
      () => {},
    );
    return () => {
      live = false;
    };
  }, [client, ticket]);
  if (held.length === 0) return null;
  const waits = held.some((d) => d.state === "open");
  const id = `decisions-${ticket}`;
  return (
    <section aria-labelledby={id}>
      <Card className="flex flex-col gap-4 border-[#FDE68A]">
        <h2 id={id} className="m-0 text-[15px] font-semibold">
          {waits ? "Waits for a decision" : "Decision"}
        </h2>
        {held.map((d) => (
          <DecisionCard key={d.id} client={client} events={events} decision={d} />
        ))}
      </Card>
    </section>
  );
}
