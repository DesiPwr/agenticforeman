package scheduler

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// ErrWorkerRefused is a worker refusing a ticket it was given before
// building any of it, as it cannot bring the ticket's stack up as the
// conductor would: it has no pack, another pack version, or not
// the stack's runner image. The conductor then builds the ticket itself.
var ErrWorkerRefused = errors.New("the worker refused the ticket")

// ErrHeldForPerson is a worker stopping a ticket for a person's decision
// no builder can make, such as commits already pushed out of the
// repo's shape, which only a force push could reword. The ticket is held,
// neither stalled for the architect nor built again elsewhere.
var ErrHeldForPerson = errors.New("the worker held the ticket for a person")

// Workers build tickets on worker machines. Limits count per
// machine: the run's builders are the conductor's own, and each
// worker adds its slots, so a run with workers builds more at once. In
// production a run a server starts has the server's desk here
// (internal/conductor); a run outside a server has none.
type Workers interface {
	// Slots are each online worker's slots by name: the lower of what the
	// operator approved and what it can afford now, never below 0.
	Slots(ctx context.Context) (map[string]int, error)
	// Build builds t on machine, as the conductor's builder would, and
	// returns its pull request.
	Build(ctx context.Context, machine string, t tracker.Ticket) (github.PR, error)
}

// Room is what the run has free as it places a ticket: the conductor's
// free builders and how many build there now, and each worker's free
// slots by name. WorkerFree nil means the run has no Workers, and
// workers' figures stand as reported.
type Room struct {
	ConductorFree int
	ConductorBusy int
	WorkerFree    map[string]int
	// WorkerOnline are the workers that report slots for the run: online
	// and eligible for it, whether or not a slot is free.
	WorkerOnline map[string]bool
	// Placed counts the tickets the run is building on each worker, by
	// name, which count as busy before the worker's lease or report says
	// so.
	Placed map[string]int
	// ConductorHeld is why the conductor's own capacity checks fail now,
	// "" when they pass; set only while a worker has a slot free, so a
	// held conductor leaves its tickets to the workers.
	ConductorHeld string
}

// placedOnWorkers counts the run's building tickets by the worker each was
// placed on.
func (s *Scheduler) placedOnWorkers(l *loop) map[string]int {
	out := map[string]int{}
	for key := range l.inflight {
		if m := s.placedOn(key); m != Conductor {
			out[m]++
		}
	}
	return out
}

// conductorBusy counts the tickets building on the conductor itself: those
// its builders run, less any handed to a worker through Remote, which take
// a conductor builder but build elsewhere.
func (s *Scheduler) conductorBusy(l *loop) int {
	n := 0
	for key := range l.inflight {
		if _, ok := l.onWorker[key]; !ok && s.placedOn(key) == Conductor {
			n++
		}
	}
	return n
}

// RoomPlacement is a Placement that weighs the run's room as it places.
// The scheduler uses PlaceIn when its Placement has it.
type RoomPlacement interface {
	PlaceIn(ctx context.Context, t tracker.Ticket, room Room) (Place, error)
}

// conductorBuilding counts the tickets the run builds on the conductor,
// the ones its builders count against.
func (l *loop) conductorBuilding() int {
	return len(l.inflight) - len(l.onWorker)
}

// conductorFull is whether every conductor builder is busy.
func (s *Scheduler) conductorFull(l *loop) bool {
	return l.conductorBuilding() >= s.scale.capacity(RoleBuilder)
}

// room is what the run has free now. A worker whose slots do not read
// adds none this time.
func (s *Scheduler) room(ctx context.Context, l *loop) Room {
	// Fix rounds on open pull requests waiting for a builder go first.
	r := Room{ConductorFree: s.conductorFreeForNew(l), ConductorBusy: s.conductorBusy(l),
		Placed: s.placedOnWorkers(l)}
	if s.d.Workers == nil {
		return r
	}
	slots, err := s.d.Workers.Slots(ctx)
	if err != nil {
		s.log.Warn("could not read the workers' slots, so none build this time", "err", err)
		slots = nil
	}
	busy := map[string]int{}
	for _, m := range l.onWorker {
		busy[m]++
	}
	// A round handed to a pinned worker holds a slot there.
	for key, m := range l.roundOn {
		if _, built := l.onWorker[key]; l.inflight[key] && !built {
			busy[m]++
		}
	}
	r.WorkerFree, r.WorkerOnline = map[string]int{}, map[string]bool{}
	for m, n := range slots {
		r.WorkerOnline[m] = true
		if free := n - busy[m]; free > 0 {
			r.WorkerFree[m] = free
		}
	}
	r.ConductorHeld = s.conductorHeld(ctx, l, r)
	return r
}

// conductorHeld is why the conductor's own capacity checks fail now, when a
// worker has a slot free; "" when they pass, when no worker could take the
// ticket instead, or when the weekly cap would stop the run, which roomFor
// does. The check records nothing: roomFor does that if the conductor is
// chosen all the same.
func (s *Scheduler) conductorHeld(ctx context.Context, l *loop, room Room) string {
	if s.d.Capacity == nil || room.ConductorFree == 0 || !room.workerFree() {
		return ""
	}
	v := s.d.Capacity.Check(ctx, l.conductorBuilding(), l.starting)
	if v.OK() || v.Stop {
		return ""
	}
	return "its own capacity check fails: " + v.Reason
}

// workerFree is whether a worker has a slot free.
func (r Room) workerFree() bool {
	for _, n := range r.WorkerFree {
		if n > 0 {
			return true
		}
	}
	return false
}

// free is whether the room has a builder or slot free anywhere.
func (r Room) free() bool {
	if r.ConductorFree > 0 {
		return true
	}
	for _, n := range r.WorkerFree {
		if n > 0 {
			return true
		}
	}
	return false
}

// withRoom caps cands by the run's room: the conductor's free builders,
// and with workers each worker's free slots. A worker the run is building
// more tickets on than it counts busy has the rest counted busy too.
func withRoom(cands []Candidate, room Room) []Candidate {
	out := make([]Candidate, len(cands))
	for i, c := range cands {
		switch {
		case c.Machine == Conductor:
			c.FreeSlots, c.Busy = room.ConductorFree, room.ConductorBusy
			c.Held = cmp.Or(room.ConductorHeld, c.Held)
		case room.WorkerFree != nil:
			c.FreeSlots = min(c.FreeSlots, room.WorkerFree[c.Machine])
		}
		if more := room.Placed[c.Machine] - c.Busy; c.Machine != Conductor && more > 0 {
			c.Busy += more
			if room.WorkerFree == nil {
				c.FreeSlots -= more
			}
		}
		out[i] = c
	}
	return out
}

// buildOnWorker builds t on machine through the run's Workers, the
// conductor keeping its record and moving it in the tracker as for its own
// builds. Its pull request is watched like a conductor build's; an error
// ends the build stalled, for a person. c is the ticket's earlier work,
// nil when it has none: the worker builds on its pushed branch toward its
// open pull request, and the conductor's worktree of it stays as
// it is until the ticket ends.
func (s *Scheduler) buildOnWorker(ctx context.Context, machine string, t tracker.Ticket, c *carried) result {
	var sb sandbox.Sandbox
	before := 0
	if c != nil {
		sb, before = sandbox.Sandbox{Key: t.Key, Branch: c.branch}, c.pr
		s.appendEvent(ctx, store.Event{Kind: EventContinued, Subject: t.Key, Body: continuedOn(c)})
	}
	s.save(ctx, store.Ticket{Key: t.Key, State: StateBuilding, Branch: sb.Branch, PR: before, Attempts: 1})
	resume := s.workerResume(ctx, t)
	pr, err := s.buildThere(ctx, machine, t, c, resume)
	if h := heldCause(ctx); h != nil && err != nil {
		return s.heldOnWorker(ctx, machine, t, sb.Branch, before, h)
	}
	if errors.Is(err, ErrWorkerRefused) {
		s.log.Info("a worker refused the ticket, so the conductor builds it", "ticket", t.Key, "machine", machine, "err", err)
		return result{key: t.Key, t: t, err: err, refusedOn: machine, carried: c}
	}
	if errors.Is(err, ErrTakenBack) {
		// Placed again rather than stalled: the worker went
		// away, or never took or acknowledged the grant. A ticket pinned
		// there stalls instead (refusedPinned), so it records no move.
		if !s.keptOnPinned(ctx, t.Key, machine) {
			s.recordMove(ctx, t.Key, machine, Conductor, err.Error())
		}
		return result{key: t.Key, t: t, err: err, refusedOn: machine, takenBack: true, carried: c}
	}
	// The worker had the build and its note: no later build is told it again.
	s.tookOnWorker(ctx, t.Key, resume)
	if errors.Is(err, ErrHeldForPerson) {
		s.log.Warn("the worker held the ticket for a person", "ticket", t.Key, "machine", machine, "err", err)
		s.save(ctx, store.Ticket{Key: t.Key, State: StateHeld, Waits: err.Error(), Branch: sb.Branch, PR: before, Attempts: 1})
		return result{key: t.Key, t: t, err: err, held: err.Error()}
	}
	var none *ship.NoChange
	if errors.As(err, &none) {
		return result{key: t.Key, t: t, sb: sandbox.Sandbox{Key: t.Key, Branch: none.Branch}, attempt: 1,
			noChange: none, kept: fmt.Sprintf("branch %s, built on %s", none.Branch, machine)}
	}
	if err != nil {
		s.log.Warn("the build on a worker failed", "ticket", t.Key, "machine", machine, "err", err)
		s.save(ctx, store.Ticket{Key: t.Key, State: StateStalled, Branch: sb.Branch, PR: before, Attempts: 1})
		return result{key: t.Key, t: t, err: err}
	}
	// The pull request is waited on, and checked against a moved base, as
	// the branch the worker pushed, which only the conductor's grant names
	sb = sandbox.Sandbox{Key: t.Key, Branch: cmp.Or(pr.Branch, sb.Branch)}
	s.save(ctx, store.Ticket{Key: t.Key, State: StateReview, Branch: sb.Branch, PR: pr.Number, Attempts: 1})
	return result{key: t.Key, t: t, sb: sb, pr: &pr, attempt: 1}
}

// heldOnWorker holds t, whose build on machine an operator's hold stopped,
// as heldResult does a conductor build's: recorded past the stop, or the
// ticket would read building with no build, which neither a hold nor a
// resume can take. Its person's note stays untaken, as a resumed event after
// the hold's would read as the hold's end; afm resume writes a newer one.
func (s *Scheduler) heldOnWorker(ctx context.Context, machine string, t tracker.Ticket, branch string, pr int, h *heldByOperator) result {
	ctx = context.WithoutCancel(ctx)
	// The worker may have pushed a branch since the build began.
	if now, err := s.d.Store.GetTicket(ctx, s.cfg.RunID, t.Key); err == nil {
		branch, pr = cmp.Or(now.Branch, branch), cmp.Or(now.PR, pr)
	}
	why := OperatorHeldWaits(h.By, h.Reason)
	s.save(ctx, store.Ticket{Key: t.Key, State: StateHeld, Waits: why, Branch: branch, PR: pr, Attempts: 1})
	s.stopLeases(ctx, t.Key)
	s.log.Info("held by the operator; its build on a worker stopped", "ticket", t.Key, "machine", machine, "by", h.By)
	return result{key: t.Key, t: t, held: why}
}

// continuedOn is the continued event of earlier work c a worker builds on.
func continuedOn(c *carried) string {
	body, _ := json.Marshal(continuedBody{Branch: c.branch, PR: c.pr, FromRun: c.run}) // always encodes
	return string(body)
}

func (s *Scheduler) buildThere(ctx context.Context, machine string, t tracker.Ticket, c *carried, r *store.Resume) (github.PR, error) {
	if err := s.moveTo(ctx, t.Key, s.cfg.InProgressState); err != nil {
		return github.PR{}, fmt.Errorf("move to %s: %w: %w", s.cfg.InProgressState, ErrTracker, err)
	}
	pr, err := s.buildOn(ctx, machine, t, c, r)
	if err != nil {
		return github.PR{}, fmt.Errorf("build %s on %s: %w", t.Key, machine, err)
	}
	return pr, nil
}

// buildRefused builds on the conductor a ticket worker r.refusedOn refused
// before building any of it, or had taken back from it: it
// keeps its place in the run, its leases and
// its tracker state, and the record says why it moved. It takes a conductor
// builder past the run's count only while this one build lasts, as the
// ticket was already counted as started.
func (s *Scheduler) buildRefused(ctx context.Context, l *loop, r result) {
	delete(l.onWorker, r.key)
	l.stopped(r.key)
	p := Place{Machine: Conductor, Why: fmt.Sprintf("the conductor builds it: %s refused it: %v", r.refusedOn, r.err)}
	if r.takenBack {
		p.Why = fmt.Sprintf("the conductor builds it: it was taken back from %s: %v", r.refusedOn, r.err)
	}
	s.recordEvent(ctx, r.key, EventPlaced, Placed(p))
	// The build reads where the ticket is placed: still the refusing worker,
	// a run with Remote would hand it back there, where the grant carries no
	// stack, and it would build without one.
	s.keepPlaced(r.key, Conductor)
	// Its earlier work goes back with it, as launch takes it again.
	if r.carried != nil {
		l.continuing[r.key] = r.carried
	}
	s.launch(ctx, l, r.t, "")
}
