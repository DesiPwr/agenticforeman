package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Why a decision resumed a ticket, as its resume's Reason starts. The
// repair on start reads them to find a decision's resume no run took.
const (
	reasonHeldForDecision = "held for decision "
	reasonTicketRequest   = "waited on its ticket request, decision "
)

// TicketMover moves a ticket to a status in the tracker. Every tracker is
// one.
type TicketMover interface {
	MoveTo(ctx context.Context, key, state string) error
}

// ResumeStore keeps a resume and the ticket it puts back. *store.Store is
// one.
type ResumeStore interface {
	HoldEvents
	RequestResume(ctx context.Context, r store.Resume) (store.Resume, error)
	SaveTicket(ctx context.Context, t store.Ticket) error
}

// ResumeTicket puts ticket t back in the queue with resume rs, the one way
// afm resume and a person's decision both do it, so they cannot drift
// move, an ErrTracker, leaves the ticket as it was. Then the resume is kept
// for the run that builds t next, and t is marked resumed: a running run
// starts it at its next read of the tracker, any other when it next runs.
func ResumeTicket(ctx context.Context, q TicketMover, st ResumeStore, ready string, running bool, t store.Ticket, rs store.Resume) (store.Resume, error) {
	// The holds asked before the resume end with it, before anything else
	// changes: a failure leaves the ticket as it was.
	if err := clearHolds(ctx, st, rs.RunID, t.Key); err != nil {
		return store.Resume{}, err
	}
	if err := q.MoveTo(ctx, t.Key, ready); err != nil {
		return store.Resume{}, fmt.Errorf("move %s to %s: %w: %w", t.Key, ready, ErrTracker, err)
	}
	kept, err := st.RequestResume(ctx, rs)
	if err != nil {
		return store.Resume{}, err //nolint:wrapcheck // store errors say what failed
	}
	t.State, t.Waits = StateResumed, ""
	if running {
		t.Waits = WaitResumeApplied
	}
	if err := st.SaveTicket(ctx, t); err != nil {
		return store.Resume{}, err //nolint:wrapcheck // as above
	}
	return kept, nil
}

// WaitNewPlan is why a ticket resumed with --replan waits in the running
// run that held it: that run builds only on its own plan, which the person
// asked to replace, so a new plan's run builds it.
const WaitNewPlan = "resumed for a new plan: a new plan with it (afm plan --ticket) builds it, not this run"

// ResumeForNewPlan puts t, held in a running run, back in the tracker's
// ready status for a new plan, as ResumeTicket does, keeping rs for the run
// that builds it next, but leaves it held in its run, waiting for that
// plan: marked resumed, the run would build it again on the plan the
// person asked to replace, without the lease the new plan gave it.
func ResumeForNewPlan(ctx context.Context, q TicketMover, st ResumeStore, ready string, t store.Ticket, rs store.Resume) (store.Resume, error) {
	if err := clearHolds(ctx, st, rs.RunID, t.Key); err != nil {
		return store.Resume{}, err
	}
	if err := q.MoveTo(ctx, t.Key, ready); err != nil {
		return store.Resume{}, fmt.Errorf("move %s to %s: %w: %w", t.Key, ready, ErrTracker, err)
	}
	kept, err := st.RequestResume(ctx, rs)
	if err != nil {
		return store.Resume{}, err //nolint:wrapcheck // store errors say what failed
	}
	t.State, t.Waits = StateHeld, WaitNewPlan
	if err := st.SaveTicket(ctx, t); err != nil {
		return store.Resume{}, err //nolint:wrapcheck // as above
	}
	return kept, nil
}

// resumeKeeper is the scheduler's decisions and store as one ResumeStore.
type resumeKeeper struct {
	d  Decisions
	st Store
}

func (k resumeKeeper) RequestResume(ctx context.Context, r store.Resume) (store.Resume, error) {
	return k.d.RequestResume(ctx, r) //nolint:wrapcheck // store errors say what failed
}

func (k resumeKeeper) SaveTicket(ctx context.Context, t store.Ticket) error {
	return k.st.SaveTicket(ctx, t) //nolint:wrapcheck // as above
}

func (k resumeKeeper) ListSubjectEvents(ctx context.Context, runID int64, subject string, kinds ...string) ([]store.Event, error) {
	return k.st.ListSubjectEvents(ctx, runID, subject, kinds...) //nolint:wrapcheck // as above
}

func (k resumeKeeper) AppendEvent(ctx context.Context, e store.Event) (store.Event, error) {
	return k.st.AppendEvent(ctx, e) //nolint:wrapcheck // as above
}

// resumeByDecision resumes key with rs as afm resume does, keeping the
// branch and pull request the ticket has in this run. Like afm resume it
// puts back only a ticket held or stalled, or one this run has not seen;
// any other, such as one merged or closed since, keeps its state and its
// tracker status and only gets the resume kept. When the tracker cannot be
// moved the resume is still kept, so the next start of the run repairs it
// (see repairDecisionResume).
func (s *Scheduler) resumeByDecision(ctx context.Context, key string, rs store.Resume) error {
	rs.RunID = s.cfg.RunID
	t, err := s.d.Store.GetTicket(ctx, s.cfg.RunID, key)
	switch {
	case errors.Is(err, store.ErrNotFound):
		t = store.Ticket{RunID: s.cfg.RunID, Key: key, Repo: s.repoOf(key)}
	case err != nil:
		return fmt.Errorf("read %s to resume it: %w", key, err)
	case t.State != StateHeld && t.State != StateStalled:
		_, err := s.d.Decisions.RequestResume(ctx, rs)
		return err //nolint:wrapcheck // store errors say what failed
	}
	_, err = ResumeTicket(ctx, s.d.Tracker, resumeKeeper{d: s.d.Decisions, st: s.d.Store}, s.cfg.Query.State, true, t, rs)
	if !errors.Is(err, ErrTracker) {
		return err
	}
	s.log.Warn("move a ticket a decision resumed to ready; the next start of the run moves it", "ticket", key, "err", err)
	if _, kerr := s.d.Decisions.RequestResume(ctx, rs); kerr != nil {
		return fmt.Errorf("%w; keep its resume: %w", err, kerr)
	}
	return nil
}

// repairDecisionResume puts back a held or stalled ticket of this run that
// a decision resumed but no build took, moving the tracker to ready where
// it was not, as an earlier afm left it before decisions moved it
// its branch once the tracker lists it.
func (s *Scheduler) repairDecisionResume(ctx context.Context, l *loop, t store.Ticket, c *carried) bool {
	if t.State != StateHeld && t.State != StateStalled {
		return false
	}
	rs, err := s.d.Store.ListResumes(ctx, t.Key)
	if err != nil {
		s.log.Warn("read the ticket's resumes", "ticket", t.Key, "err", err)
		return false
	}
	// Only a resume newer than the ticket's last hold for a person puts it
	// back: a hold recorded after it is the later word.
	if !slices.ContainsFunc(rs, func(r store.Resume) bool {
		return r.TakenBy == 0 && r.RunID == s.cfg.RunID && byDecision(r) && !s.heldSince(ctx, t.Key, r)
	}) {
		return false
	}
	if st := s.trackerTicket(ctx, t.Key).Status; st != s.cfg.Query.State {
		if err := s.moveTo(ctx, t.Key, s.cfg.Query.State); err != nil {
			s.log.Warn("move a ticket a decision resumed to ready", "ticket", t.Key, "err", err)
			return false
		}
		s.log.Info("moved a ticket a decision resumed to ready", "ticket", t.Key, "was", st)
	}
	t.State, t.Waits = StateResumed, WaitResumeApplied
	s.save(ctx, t)
	l.continuing[t.Key] = c
	return true
}

// byDecision reports whether a person's decision asked for the resume.
func byDecision(r store.Resume) bool {
	return strings.HasPrefix(r.Reason, reasonHeldForDecision) || strings.HasPrefix(r.Reason, reasonTicketRequest)
}
