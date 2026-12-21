package scheduler

import (
	"context"
	"log/slog"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Decisions are the decisions put to a person: those open in the run's repo
// hold their tickets, and the run mirrors them to the tracker. *store.Store
// is one.
type Decisions interface {
	decision.TrackerStore
	RepoOpenPersonDecisions(ctx context.Context, runID int64) ([]store.PersonDecision, error)
	// For applying an answered decision: the held tickets resume, in their
	// builder session when they have one, and a consumer may get a lease to
	// extend a merged producer's contract.
	RepoUnappliedPersonDecisions(ctx context.Context, runID int64) ([]store.PersonDecision, error)
	MarkPersonDecisionApplied(ctx context.Context, id int64) error
	// For a decision whose chosen option's tracker changes failed: open
	// again with why, so its tickets stay held.
	ReopenPersonDecision(ctx context.Context, id int64, why string) error
	// For afm's one item per unreachable MCP server: each ticket that
	// meets the server joins the tickets it holds.
	AddPersonDecisionHold(ctx context.Context, id int64, key string) (store.PersonDecision, error)
	FrozenContract(ctx context.Context, runID int64, surface string) (store.ContractVersion, error)
	RequestLease(ctx context.Context, l store.Lease) (store.Lease, error)
	RequestResume(ctx context.Context, r store.Resume) (store.Resume, error)
	TicketSessions(ctx context.Context, runID int64, key string) ([]store.SessionSummary, error)
	// For reading back the ticket request a decision was filed for, and
	// the run's requests the repair on start sees to.
	decision.RequestStore
	ListKindEvents(ctx context.Context, runID int64, kinds ...string) ([]store.Event, error)
}

// openDecisions are the open decisions of the run's repo, read once per
// listing. A store that cannot be read holds every ticket until the next
// listing (ok false): starting a ticket a person must decide on first is
// the worse mistake.
func (s *Scheduler) openDecisions(ctx context.Context) ([]store.PersonDecision, bool) {
	if s.d.Decisions == nil {
		return nil, true
	}
	open, err := s.d.Decisions.RepoOpenPersonDecisions(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read the decisions open for a person; no ticket starts until they can be read", "err", err)
		return nil, false
	}
	return open, true
}

// holdingDecisions are the decisions that hold tickets: the open ones and,
// when an architect applies answers during the run, those answered but not
// yet applied, so a held ticket starts with the decision as its
// instruction.
func (s *Scheduler) holdingDecisions(ctx context.Context) ([]store.PersonDecision, bool) {
	open, ok := s.openDecisions(ctx)
	if !ok || s.d.Decisions == nil || s.d.Architect == nil {
		return open, ok
	}
	answered, err := s.d.Decisions.RepoUnappliedPersonDecisions(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read the answered decisions; no ticket starts until they can be read", "err", err)
		return nil, false
	}
	return append(open, answered...), true
}

// decisionHeld reports whether a decision holds the ticket, recording it as
// waiting for that decision, which keeps the run going. Once a person
// answers, and the answer is applied when an architect runs, the next
// listing starts it.
func (s *Scheduler) decisionHeld(ctx context.Context, l *loop, open []store.PersonDecision, key string) bool {
	d, ok := decision.Holding(open, key)
	if ok {
		l.decisionWaits[key] = true
		s.holdWaiting(ctx, l, key, slog.LevelInfo, decision.Waits(d), "decision", d.ID)
	}
	return ok
}

// syncDecisions files as question tickets the repo's open decisions only
// the product owner can decide, and those of the kinds the pack sends to
// the tracker, and reads the answers given on every decision's ticket, when
// the tracker can do each. A failure is logged and tried again on the next
// tick.
func (s *Scheduler) syncDecisions(ctx context.Context) {
	if s.d.Decisions == nil {
		return
	}
	open, ok := s.openDecisions(ctx)
	if !ok || len(open) == 0 {
		return
	}
	if f, ok := s.d.Tracker.(decision.Filer); ok {
		s.fileDecisions(ctx, f, open)
		// Read again: the filing gave decisions their question tickets.
		if open, ok = s.openDecisions(ctx); !ok {
			return
		}
	}
	if c, ok := s.d.Tracker.(tracker.CommentLister); ok {
		if err := decision.ReadAnswers(ctx, s.d.Decisions, c, open); err != nil {
			s.log.Warn("read answers to decisions in the tracker", "err", err)
		}
	}
}

// fileDecisions files as question tickets the open decisions only the
// product owner can decide, then those of the kinds the pack lists, within
// the run's hourly cap: reaching it stops the run's filing until a person
// clears it.
func (s *Scheduler) fileDecisions(ctx context.Context, f decision.Filer, open []store.PersonDecision) {
	allow, stopped := s.filingAllowance(ctx)
	if stopped {
		return
	}
	owner, byKind := decision.ForTracker(open, s.cfg.DecisionsInTracker)
	for _, g := range []struct {
		ds      []store.PersonDecision
		because string
	}{{owner, decision.BecauseProductOwner}, {byKind, decision.BecauseKind}} {
		res, err := decision.FileQuestions(ctx, s.d.Decisions, f, s.cfg.Query, g.ds,
			decision.Filing{Now: s.cfg.Clock(), Allow: allow, Because: g.because})
		for _, key := range res.Keys {
			s.filed(ctx, key)
		}
		if err != nil {
			s.log.Warn("file decisions in the tracker", "err", err)
		}
		if res.Capped {
			s.stopFiling(ctx)
			return
		}
	}
}

// isQuestion reports whether a ticket is a question for a person, which is
// never built.
func isQuestion(t tracker.Ticket) bool {
	return strings.HasPrefix(t.Title, "Q:") || hasLabel(t.Labels, tracker.LabelQuestion)
}

func hasLabel(labels []string, want string) bool {
	for _, l := range labels {
		if strings.EqualFold(l, want) {
			return true
		}
	}
	return false
}
