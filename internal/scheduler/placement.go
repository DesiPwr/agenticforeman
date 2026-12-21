package scheduler

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Conductor is the machine afm itself runs on, which builds every ticket
// no worker machine was chosen for.
const Conductor = "conductor"

// Place is the machine a ticket builds on, and why it was chosen, for the
// ticket's record.
type Place struct {
	Machine string
	Why     string
}

// Placement chooses the machine each ticket builds on, as it is about to
// start. It is the one place that choice is made, so worker
// machines plug in here without the scheduler knowing them.
type Placement interface {
	Place(ctx context.Context, t tracker.Ticket) (Place, error)
}

// ConductorOnly places every ticket on the conductor: how afm builds
// before any worker machine joins.
type ConductorOnly struct{}

// Place chooses the conductor.
func (ConductorOnly) Place(context.Context, tracker.Ticket) (Place, error) {
	return Place{Machine: Conductor, Why: "no worker machine has joined, so the conductor builds every ticket"}, nil
}

// EventPlaced records where a ticket builds and why: its subject
// is the ticket and its body a Placed.
const EventPlaced = "placed"

// Placed is a placed event's body.
type Placed struct {
	Machine string `json:"machine"`
	Why     string `json:"why"`
}

// placement is the run's placement, today's when none was given.
func (s *Scheduler) placement() Placement {
	if s.d.Placement == nil {
		return ConductorOnly{}
	}
	return s.d.Placement
}

// choose asks where t builds, given the run's room, and returns the place
// with the worker to build on through Workers, "" for the conductor's own
// job. A choice the placement cannot make leaves the ticket on the
// conductor with a zero place, which is not recorded; a worker the run
// cannot build on now leaves it there too, the place then naming the
// conductor and why. A run with no Workers but a Remote builds a
// ticket placed on a worker as the conductor's own job, which hands its
// builder's step to that worker, so it takes a conductor builder.
func (s *Scheduler) choose(ctx context.Context, l *loop, t tracker.Ticket, room Room) (Place, string) {
	p, err := s.ask(ctx, t, room)
	var cannot string
	var uw *UsageWaitError
	switch {
	case errors.As(err, &uw):
		// No machine is under the plan usage limit, so the ticket waits
		// rather than start where it would be refused.
		if why := uw.Error(); l.waits[t.Key] != why {
			s.log.Info("waits on plan usage", "ticket", t.Key, "why", why)
		}
		l.usageWaits[t.Key] = uw.Error()
		// It waits for room as one held by the capacity checks does, so
		// the run goes on until a machine falls under the limit.
		l.roomWait[t.Key] = true
		return Place{}, ""
	case err != nil:
		s.log.Warn("could not place the ticket, so the conductor builds it", "ticket", t.Key, "err", err)
		return Place{}, ""
	case p.Machine == Conductor:
		s.log.Debug("placed", "ticket", t.Key, "machine", p.Machine, "why", p.Why)
		return p, ""
	case s.d.Workers == nil && s.d.Remote != nil:
		s.log.Info("placed on a worker machine, which the conductor hands it to", "ticket", t.Key, "machine", p.Machine, "why", p.Why)
		return p, ""
	case s.d.Workers == nil:
		cannot = "afm cannot build on worker machines in this run"
	case room.WorkerFree[p.Machine] <= 0:
		cannot = fmt.Sprintf("afm cannot build on %s now, as the run has no free slot on it", p.Machine)
	default:
		// Earlier work moves with the ticket once it is all pushed.
		if cannot = s.leftOnConductor(ctx, l, t.Key, p.Machine); cannot == "" {
			s.log.Info("placed on a worker machine", "ticket", t.Key, "machine", p.Machine, "why", p.Why)
			return p, p.Machine
		}
	}
	s.log.Warn("placed on a worker machine the run cannot build on, so the conductor builds it",
		"ticket", t.Key, "machine", p.Machine, "why", p.Why, "because", cannot)
	return Place{Machine: Conductor, Why: fmt.Sprintf("the conductor builds it: %s was chosen, but %s. %s", p.Machine, cannot, p.Why)}, ""
}

// ask asks the placement, with the room when it weighs one.
func (s *Scheduler) ask(ctx context.Context, t tracker.Ticket, room Room) (Place, error) {
	if rp, ok := s.placement().(RoomPlacement); ok {
		return rp.PlaceIn(ctx, t, room) //nolint:wrapcheck // the placement says what failed
	}
	return s.placement().Place(ctx, t) //nolint:wrapcheck // as above
}

// recordPlaced records where t builds and why, on the ticket, when the run
// has a placement configured, and keeps the machine for its build.
func (s *Scheduler) recordPlaced(ctx context.Context, key string, p Place) {
	if s.d.Placement != nil && p.Machine != "" {
		s.recordEvent(ctx, key, EventPlaced, Placed(p))
	}
	s.keepPlaced(key, p.Machine)
}

// place asks where t builds and keeps the answer for its build, as a
// stall retry starts. A choice it cannot make, or a worker on a
// scheduler that cannot hand work to workers (no Remote), leaves the
// ticket on the conductor.
func (s *Scheduler) place(ctx context.Context, t tracker.Ticket) {
	if s.pinnedToConductor(ctx, t.Key) {
		s.keepPlaced(t.Key, Conductor)
		return
	}
	p, err := s.placement().Place(ctx, t)
	switch {
	case err != nil:
		s.log.Warn("could not place the ticket, so the conductor builds it", "ticket", t.Key, "err", err)
	case p.Machine != Conductor && p.Machine != "" && s.d.Remote == nil:
		s.log.Warn("placed on a worker machine, which this run cannot hand work to, so the conductor builds it",
			"ticket", t.Key, "machine", p.Machine, "why", p.Why)
	case p.Machine != "":
		s.log.Info("placed", "ticket", t.Key, "machine", p.Machine, "why", p.Why)
	}
	s.keepPlaced(t.Key, p.Machine)
}

// keepPlaced keeps the machine key's build hands it to: the conductor
// when none, or when the run cannot hand work to workers (no Remote).
func (s *Scheduler) keepPlaced(key, machine string) {
	if machine == "" || s.d.Remote == nil {
		machine = Conductor
	}
	s.placedMu.Lock()
	defer s.placedMu.Unlock()
	if s.placed == nil {
		s.placed = map[string]string{}
	}
	s.placed[key] = machine
}

// placedOn is the machine t was last placed on, the conductor when none.
func (s *Scheduler) placedOn(key string) string {
	s.placedMu.Lock()
	defer s.placedMu.Unlock()
	if m := s.placed[key]; m != "" {
		return m
	}
	return Conductor
}
