package scheduler

import (
	"context"
	"strings"
)

// keptOut reports whether key, dropped from the run, stays out of it: by
// an operator's afm drop, a person's answer to a drop decision, or the
// tracker closing it. Nothing automatic brings it back, neither the join
// of a ticket filed by a ticket request nor one filed under the epic
// (a run once took a dropped ticket back within a second, as the drop
// moved it to the ready state its request's join reads). Only a
// person naming it again, as afm run --continue <run> --ticket does,
// after the drop, brings it back. A drop that cannot be read keeps it
// out, as joining it could build a ticket a person took out.
func (s *Scheduler) keptOut(ctx context.Context, l *loop, key string) bool {
	if !l.dropped[key] {
		return false
	}
	evs, err := s.d.Store.ListSubjectEvents(ctx, s.cfg.RunID, key, EventDropped, EventTicketAdded)
	if err != nil {
		s.log.Warn("read whether a person added a dropped ticket again; it stays out", "ticket", key, "err", err)
		return true
	}
	out := true
	for _, e := range evs {
		switch {
		case e.Kind == EventDropped:
			out = true
		case !afmAdded(e.Body):
			out = false
		}
	}
	return out
}

// afmAdded reports whether by, who a ticket_added event names, is afm
// itself, filing a ticket request's ticket or rerouting one, not a person.
func afmAdded(by string) bool {
	return by == "afm" || strings.HasPrefix(by, requestAdder)
}
