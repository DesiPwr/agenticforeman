package scheduler

import (
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// linker records a link between two tickets and reads it back, leaving one
// already there as it is. Every tracker is one.
type linker interface {
	Link(ctx context.Context, from, to string, kind tracker.LinkKind) error
}

// order writes an answer's "hold o.Ticket until o.After merges" as a
// tracker blocks link, o.After blocking o.Ticket and never the reverse, so
// the tracker keeps the order every later plan reads rather than only afm's
// store. The tracker's Link leaves a link
// already there as it is and reads the link back.
func (s *Scheduler) order(ctx context.Context, a *applying, o plan.Order) {
	link := fmt.Sprintf("%s %s %s", o.After, tracker.LinkBlocks, o.Ticket)
	lk, ok := s.d.Tracker.(linker)
	if !ok {
		s.log.Warn("the tracker cannot link tickets; a person must add the blocks link", "link", link, "decision", a.d.ID)
		a.changed[o.Ticket] = append(a.changed[o.Ticket],
			fmt.Sprintf("It waits for %s to merge, but the tracker cannot link tickets: a person must link %s.", o.After, link))
		return
	}
	if err := lk.Link(ctx, o.After, o.Ticket, tracker.LinkBlocks); err != nil {
		s.log.Warn("write the order as a blocks link", "link", link, "decision", a.d.ID, "err", err)
		a.changed[o.Ticket] = append(a.changed[o.Ticket],
			fmt.Sprintf("It waits for %s to merge, but linking %s in the tracker failed: %v. A person must add it.", o.After, link, err))
		return
	}
	s.recordStep(ctx, appliedBody{Decision: a.d.ID, Ticket: o.Ticket, By: a.d.AnsweredBy, Step: StepOrdered, Link: link,
		Detail: fmt.Sprintf("Linked %s in the tracker: it waits for %s to merge.", link, o.After)})
	a.changed[o.Ticket] = append(a.changed[o.Ticket], fmt.Sprintf("It waits for %s to merge: the tracker now has %s.", o.After, link))
}
