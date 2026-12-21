import type { FeedItem, FeedOption } from "@/api/types";

// aheadId names the option Needs you adds to a circular wait. It is not a
// feed option: the operator feed (api.operator-feed v1) offers none for a
// circular wait, so the screen merges it through the ticket's own merge,
// with why, as afm merge --ahead-of-order does.
export const aheadId = "needs:ahead-of-order";

const ahead: FeedOption = {
  id: aheadId,
  label: "Merge ahead of order",
  why: "breaks the circular wait; afm records why and who",
  text: "required",
  undo: false,
};

// optionsOf are what an item offers: the feed's options, and Merge ahead of
// order for a circular wait on this server. Another server's circular wait
// is merged on that server's own page.
export function optionsOf(it: FeedItem, local: boolean): FeedOption[] {
  if (it.kind === "circular" && local && it.ticket && it.run && !it.options.some((o) => o.id === aheadId)) {
    return [...it.options, ahead];
  }
  return it.options;
}
