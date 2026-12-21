package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventMoveFailed records a failed move of a ticket merged outside afm to
// the tracker's done status, under the ticket; its body is the error.
const EventMoveFailed = "tracker_move_failed"

// moveTries is how many sweeps afm tries to move a merged ticket to done
// before it puts the move to the operator once, rather than trying and
// logging every sweep forever.
const moveTries = 3

// moveQuestion begins the decision afm files when it cannot move a merged
// ticket to done.
const moveQuestion = "afm cannot move "

// The options of a move decision, in order.
const (
	moveRecord = 1 // record the merge, leaving the tracker to a person
	moveRetry  = 2 // try the move again
)

// pastAfm reports whether a tracker status is past afm's own: not the
// pack's ready, building or review status, such as done, a tester's QA
// status or a closed one. afm never moves a ticket back from one.
// An unknown status is not past them.
func pastAfm(s pack.Statuses, status string) bool {
	if status == "" {
		return false
	}
	for _, own := range []string{s.Ready, s.Building, s.Review} {
		if strings.EqualFold(status, own) {
			return false
		}
	}
	return true
}

// isMoveDecision reports whether d is afm's decision about moving its one
// ticket to done.
func isMoveDecision(d store.PersonDecision) bool {
	return d.Asker == decision.AskerAfm && strings.HasPrefix(d.Question, moveQuestion) && len(d.Tickets) == 1
}

// settleMove runs move, the tracker move of t's merge in run r, and
// reports whether the merge may be recorded. A move that keeps failing is
// tried moveTries sweeps, then put to the operator once; while that is
// open nothing is tried, and their answer either records the merge as it
// is or tries moveTries sweeps more.
func (m *merges) settleMove(ctx context.Context, r store.Run, t store.Ticket, move func(context.Context) error) (bool, error) {
	ds, err := m.moveDecisions(ctx, r, t)
	if err != nil {
		return false, err
	}
	if len(ds) > 0 {
		d := ds[0]
		if d.State == store.PersonDecisionOpen {
			return false, nil
		}
		if d.AppliedAt.IsZero() {
			if err := m.b.st.MarkPersonDecisionApplied(ctx, d.ID); err != nil {
				return false, err //nolint:wrapcheck // store errors say what failed
			}
		}
		if d.Answer == moveRecord {
			m.b.cfg.Log.Info("the operator had the merge recorded with the tracker as it is", "run", r.ID, "ticket", t.Key, "decision", d.ID)
			return true, nil
		}
	}
	moveErr := move(ctx)
	if moveErr == nil {
		return true, nil
	}
	evs, err := m.b.st.ListSubjectEvents(ctx, r.ID, t.Key, EventMoveFailed)
	if err != nil {
		return false, err //nolint:wrapcheck // as above
	}
	if err := m.b.event(ctx, r.ID, EventMoveFailed, t.Key, moveErr.Error()); err != nil {
		return false, err
	}
	// Each decision was filed after moveTries failures, so those after the
	// newest are the rest.
	if len(evs)+1-moveTries*len(ds) < moveTries {
		return false, moveErr
	}
	return false, m.askMove(ctx, r, t, moveErr)
}

// moveDecisions are afm's decisions about moving t to done in run r,
// newest first.
func (m *merges) moveDecisions(ctx context.Context, r store.Run, t store.Ticket) ([]store.PersonDecision, error) {
	all, err := m.b.st.TicketPersonDecisions(ctx, t.Key)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	var ds []store.PersonDecision
	for _, d := range all {
		if d.RunID == r.ID && isMoveDecision(d) {
			ds = append(ds, d)
		}
	}
	return ds, nil
}

// askMove puts t's failing move to the operator, naming the error.
func (m *merges) askMove(ctx context.Context, r store.Run, t store.Ticket, moveErr error) error {
	done := m.b.cfg.Pack.Statuses.Done
	q := fmt.Sprintf("%s%s to %s in the tracker after its pull request merged outside afm: %d tries failed, the last with: %v",
		moveQuestion, t.Key, done, moveTries, moveErr)
	d, err := decision.File(ctx, m.b.st, store.PersonDecision{RunID: r.ID, Asker: decision.AskerAfm, Kind: store.PersonDecisionOperator,
		Question: q, Tickets: []string{t.Key}, Recommended: moveRecord,
		Options: []string{
			fmt.Sprintf("Record the merge and leave the tracker as it is; a person moves %s if it needs it", t.Key),
			fmt.Sprintf("Try moving %s to %s again", t.Key, done),
		},
		Reason: "afm stops trying the move every sweep, so the ticket stays held until this is answered"})
	if err != nil {
		return fmt.Errorf("put the failing move to the operator: %w", err)
	}
	m.b.cfg.Log.Warn("a merged ticket's tracker move keeps failing: put to the operator", "run", r.ID, "ticket", t.Key, "decision", d.ID, "err", moveErr)
	return nil
}
