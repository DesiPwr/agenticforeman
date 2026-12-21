package app

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// orderLinkWriter records a link between two tickets and reads it back,
// leaving one already there as it is. Every tracker is one.
type orderLinkWriter interface {
	Link(ctx context.Context, from, to string, kind tracker.LinkKind) error
}

// linkOrder writes the order the approved plan infers, each ticket that
// builds on another's code, as a tracker blocks link, the producer blocking
// the consumer, so the team sees the order in the tracker and not only in
// afm's plan. A ticket using a contract another writes gains
// none: it waits for the contract to be frozen, and a blocks link read
// back would make it wait for the writer to merge. An order the
// tracker links the other way is left as it is and reported on the plan
// page. What was written is saved with the plan; once every link is
// written a continue writes none again, and a failed one is tried again.
// A failure is logged: the run builds in the plan's order either way.
func linkOrder(ctx context.Context, st *store.Store, runID int64, p plan.Plan, lk orderLinkWriter, log *slog.Logger) plan.Plan {
	if p.OrderLinked {
		return p
	}
	write, disagrees := p.OrderToLink()
	linked := true
	for i, o := range write {
		if err := lk.Link(ctx, o.Blocker, o.Ticket, tracker.LinkBlocks); err != nil {
			log.Warn("write the plan's order as a tracker blocks link", "run", runID, "link", o.Link(), "err", err)
			write[i].Error, linked = err.Error(), false
			continue
		}
		log.Info("wrote the plan's order as a tracker blocks link", "run", runID, "link", o.Link(), "why", o.Why)
	}
	for _, o := range disagrees {
		log.Warn("the plan's order disagrees with a tracker link, left as it is", "run", runID, "order", o.Disagreement())
	}
	p.OrderLinks, p.OrderDisagrees, p.OrderLinked = write, disagrees, linked
	body, err := json.Marshal(p)
	if err == nil {
		err = st.OrderLinkedPlan(ctx, runID, string(body))
	}
	if err != nil {
		log.Warn("record the tracker links written for the plan's order", "run", runID, "err", err)
	}
	return p
}
