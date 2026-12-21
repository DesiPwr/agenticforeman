package scheduler

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// movedTurn is a ticket's turn moved to a worker for plan usage, kept until
// its result comes back: the CI state to wait with again, its
// rounds counting a moved CI fix round, and for a review fix round the
// change request it answers and its round, which afm replies on once the
// worker's push lands, as makeChanges does on the conductor.
type movedTurn struct {
	ci      ciState
	changes *github.ChangeRequest
	round   int
}

// collectMoved finishes r, the result of a turn moved for plan usage: the
// pull request waits again with the turn's CI rounds counted, and a review
// fix round's reviewers are answered and asked to review again. A turn that
// did not end with a pull request leaves them be. machine is where it ran.
func (s *Scheduler) collectMoved(ctx context.Context, l *loop, r *result, machine string) {
	m := l.moved[r.key]
	delete(l.moved, r.key)
	if m == nil || r.pr == nil {
		return
	}
	r.ciRounds = max(r.ciRounds, m.ci.rounds)
	if m.changes == nil {
		return
	}
	cr := *m.changes
	s.replyOnReview(ctx, r.key, r.pr.Number, changesReply(cr, "", m.round, s.changeRounds()), reviewers(cr))
	body := fmt.Sprintf("%s asked for changes on pull request %s. The builder on %s made them (round %d of %d), "+
		"as the conductor was over the plan usage limit, and afm asked for a re-review.",
		strings.Join(reviewers(cr), ", "), cmp.Or(r.pr.URL, fmt.Sprintf("#%d", r.pr.Number)), machine, m.round, s.changeRounds())
	if err := s.d.Tracker.Comment(context.WithoutCancel(ctx), r.key, body); err != nil {
		s.log.Warn("comment", "ticket", r.key, "err", err)
	}
}

// WaitPlanUsage begins why a ticket, or a ticket's next turn, waits because
// no machine that could take it is under the plan usage limit.
const WaitPlanUsage = "waits on plan usage"

// EventUsageMoved records a ticket's next turn moved off a machine at or
// over the plan usage limit to one under it. Its subject is the
// ticket and its body a UsageMoved.
const EventUsageMoved = "usage_moved"

// The turns of a ticket with an open pull request that run on the
// conductor, as a usage move names them.
const (
	turnCatchUp   = "catch-up after its base moved"
	turnCIFix     = "CI fix round"
	turnReviewFix = "review fix round"
)

// UsageMoved is a usage move's body: the turn, the machine it left and the
// one it went to, each with its plan usage then, the limit, and all of it
// in words.
type UsageMoved struct {
	Turn      string  `json:"turn"`
	From      string  `json:"from"`
	FromUsage float64 `json:"from_usage"`
	To        string  `json:"to"`
	ToUsage   float64 `json:"to_usage"`
	Limit     float64 `json:"limit"`
	Why       string  `json:"why"`
}

// MachineUsage is one machine's plan usage, 0 to 1.
type MachineUsage struct {
	Machine string  `json:"machine"`
	Usage   float64 `json:"usage"`
}

// PlanUsage is the plan usage limit and each machine's figure, as
// placement reads them for a ticket.
type PlanUsage struct {
	Limit    float64
	Machines []MachineUsage
}

// of is machine's figure, and whether it was read.
func (p PlanUsage) of(machine string) (float64, bool) {
	for _, m := range p.Machines {
		if m.Machine == machine {
			return m.Usage, true
		}
	}
	return 0, false
}

// UsageReader reads the plan usage limit and each machine's figure as
// placement weighs them. Scored is one.
type UsageReader interface {
	PlanUsage(ctx context.Context, t tracker.Ticket) (PlanUsage, error)
}

// PlanUsage reads t's candidates' plan usage and the limit they are held to.
func (s Scored) PlanUsage(ctx context.Context, t tracker.Ticket) (PlanUsage, error) {
	need, cands, err := s.Machines.Candidates(ctx, t)
	if err != nil {
		return PlanUsage{}, fmt.Errorf("read the machines' plan usage for %s: %w", t.Key, err)
	}
	p := PlanUsage{Limit: need.usageLimit()}
	for _, c := range cands {
		p.Machines = append(p.Machines, MachineUsage{Machine: c.Machine, Usage: c.Usage})
	}
	return p, nil
}

// UsageWaitError is placement finding every machine at or over the plan
// usage limit: the ticket waits, naming each machine's figure.
type UsageWaitError struct {
	PlanUsage
}

func (e *UsageWaitError) Error() string {
	return fmt.Sprintf("%s: every machine is at or over the %s limit (%s)", WaitPlanUsage, percent(e.Limit), figures(e.Machines))
}

// Unwrap makes it an ErrNoMachine.
func (e *UsageWaitError) Unwrap() error { return ErrNoMachine }

// usageWait is the wait of a ticket every candidate is at or over the limit
// for, nil when one is under it or there is none.
func usageWait(need Need, cands []Candidate) *UsageWaitError {
	if len(cands) == 0 {
		return nil
	}
	uw := &UsageWaitError{PlanUsage{Limit: need.usageLimit()}}
	for _, c := range cands {
		if c.Usage < uw.Limit {
			return nil
		}
		uw.Machines = append(uw.Machines, MachineUsage{Machine: c.Machine, Usage: c.Usage})
	}
	return uw
}

// allOver is p's wait when every machine is at or over its limit.
func (p PlanUsage) allOver() *UsageWaitError {
	if len(p.Machines) == 0 {
		return nil
	}
	for _, m := range p.Machines {
		if m.Usage < p.Limit {
			return nil
		}
	}
	return &UsageWaitError{p}
}

func percent(v float64) string {
	return fmt.Sprintf("%.0f%%", v*100)
}

func figures(ms []MachineUsage) string {
	parts := make([]string, 0, len(ms))
	for _, m := range ms {
		parts = append(parts, m.Machine+" "+percent(m.Usage))
	}
	return strings.Join(parts, ", ")
}

// usageTurn is fixBlock's plan usage check for key's next turn, which runs
// on the conductor. With the conductor under the limit it has
// nothing to say: handled is false. At or over it, the turn moves to the
// machine under the limit placement chooses, building on the ticket's
// pushed work, and the block says it moved; with none that can
// take it, the turn waits and the block says why, naming the figures.
func (s *Scheduler) usageTurn(ctx context.Context, l *loop, key, turn string) (b block, handled bool) {
	w, ok := l.waiting[key]
	ur, reads := s.placement().(UsageReader)
	if !ok || !reads {
		return block{}, false
	}
	pu, err := ur.PlanUsage(ctx, w.t)
	if err != nil {
		s.log.Warn("read the machines' plan usage for a ticket's next turn", "ticket", key, "err", err)
		return block{}, false
	}
	at, ok := pu.of(Conductor)
	if !ok || at < pu.Limit {
		return block{}, false
	}
	to, why := s.usageTarget(ctx, l, w, pu, at)
	if to == "" {
		return block{why: why}, true
	}
	return s.moveTurn(ctx, l, w, turn, pu, at, to), true
}

// usageTarget is the worker under the limit w's next turn moves to, or ""
// and why it waits.
func (s *Scheduler) usageTarget(ctx context.Context, l *loop, w waitingPR, pu PlanUsage, at float64) (string, string) {
	if uw := pu.allOver(); uw != nil {
		return "", uw.Error()
	}
	over := fmt.Sprintf("%s: the conductor's %s is at or over the %s limit", WaitPlanUsage, percent(at), percent(pu.Limit))
	if s.d.Workers == nil {
		return "", over + ", and this run cannot hand a turn to a worker machine"
	}
	// The turn leaves the conductor, so only the workers' room counts.
	room := s.room(ctx, l)
	room.ConductorFree, room.ConductorHeld = 0, ""
	p, err := s.ask(ctx, w.t, room)
	switch {
	case err != nil:
		return "", fmt.Sprintf("%s, and no machine under it can take the turn now: %v", over, err)
	case p.Machine == "" || p.Machine == Conductor || room.WorkerFree[p.Machine] <= 0:
		return "", over + ", and no machine under it has a free slot now"
	}
	l.continuing[w.t.Key] = &carried{run: s.cfg.RunID, branch: w.sb.Branch, pr: w.pr, attempt: w.attempt}
	if cannot := s.leftOnConductor(ctx, l, w.t.Key, p.Machine); cannot != "" {
		delete(l.continuing, w.t.Key)
		return "", over + ", and " + cannot
	}
	return p.Machine, ""
}

// moveTurn hands w's next turn to machine to, recording why with both
// machines' figures, and starts it there.
func (s *Scheduler) moveTurn(ctx context.Context, l *loop, w waitingPR, turn string, pu PlanUsage, at float64, to string) block {
	key := w.t.Key
	toUsage, _ := pu.of(to)
	mv := UsageMoved{Turn: turn, From: Conductor, FromUsage: at, To: to, ToUsage: toUsage, Limit: pu.Limit}
	mv.Why = fmt.Sprintf("its %s moved from %s at %s plan usage to %s at %s, under the %s limit",
		turn, Conductor, percent(at), to, percent(toUsage), percent(pu.Limit))
	l.continuing[key].turn = mv.Why
	if turn == turnCatchUp {
		l.continuing[key].turn += "; the base branch moved and the pull request conflicts with it, so merge the base into the branch and resolve the conflicts"
	}
	if note := l.turnNotes[key]; note != "" {
		l.continuing[key].turn += ".\n\n" + note
	}
	s.recordEvent(ctx, key, EventUsageMoved, mv)
	s.log.Info("moved a ticket's next turn for plan usage", "ticket", key, "turn", turn, "from", Conductor, "from_usage", at,
		"to", to, "to_usage", toUsage, "limit", pu.Limit)
	delete(l.waiting, key)
	delete(l.awaiting, key)
	l.inflight[key] = true
	l.moved[key] = &movedTurn{ci: w.ci}
	s.recordPlaced(ctx, key, Place{Machine: to, Why: mv.Why})
	s.launch(ctx, l, w.t, to)
	return block{why: mv.Why, moved: true}
}
