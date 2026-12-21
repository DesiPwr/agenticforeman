package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// afterAnswer says what happens next with the answer to d and the tickets
// it holds. The running run that raised it, or once that ended a running
// run holding its ticket, applies it at once. A run that ended
// only because it ran out of work, leaving a ticket d holds, is continued
// here, so it applies the answer itself: such a run otherwise
// waits for afm run --continue. Any other ended run is named
// with how to continue it.
func (b *backend) afterAnswer(ctx context.Context, d store.PersonDecision) (string, error) {
	holds, err := b.holdsText(ctx, d)
	if err != nil {
		return "", err
	}
	id, running, err := b.applyingRun(ctx, d.ID)
	if err != nil {
		return "", err
	}
	if running {
		return fmt.Sprintf("Run %d applies it now.", id) + holds, nil
	}
	filed, err := b.st.GetRun(ctx, d.RunID)
	if err != nil {
		return "", err //nolint:wrapcheck // store errors say what failed
	}
	if _, ok := plan.HeldQuestionTicket(d); ok && filed.State == store.RunPlanned {
		return fmt.Sprintf("Run %d applies it once its plan is approved and the run starts.", filed.ID) + holds, nil
	}
	onHolds, err := b.endedOnHolds(ctx, filed, d)
	if err != nil {
		return "", err
	}
	if onHolds {
		if _, err := b.ContinueRun(ctx, api.RunRef(filed.ID), api.ContinueOptions{}); err != nil {
			b.cfg.Log.Warn("continue a run stopped on held tickets after an answer", "run", filed.ID, "decision", d.ID, "err", err)
			return fmt.Sprintf("Run %d stopped with nothing left to build but held tickets, but afm could not continue it (%v); "+
				"continue it with afm run --continue %d.", filed.ID, err, filed.ID), nil
		}
		return fmt.Sprintf("Run %d had stopped with nothing left to build but held tickets, so afm continues it and applies the answer now.", filed.ID) + holds, nil
	}
	return b.endedText(ctx, filed, d)
}

// endedText says that run r, which raised d, has ended, and how its
// answer gets applied: no other running run takes it, so
// continuing r does, or, when r cannot be continued, a run that builds its
// tickets.
func (b *backend) endedText(ctx context.Context, r store.Run, d store.PersonDecision) (string, error) {
	ok, _, err := continuable(ctx, b.st, r)
	if err != nil {
		return "", err
	}
	text := fmt.Sprintf("Run %[1]d has ended, and no other run takes its decision: continue it with afm run --continue %[1]d to apply it.", r.ID)
	if !ok {
		text = fmt.Sprintf("Run %d has ended and cannot be continued, so a run that builds %s applies it.", r.ID,
			cmp.Or(strings.Join(d.Tickets, ", "), "its tickets"))
	}
	if len(d.Hold) == 0 {
		return text, nil
	}
	return text + fmt.Sprintf(" %s stays held until then.", strings.Join(d.Hold, ", ")), nil
}

// holdsText says, for each ticket d holds, whether applying the answer puts
// it back in the queue or another open decision still holds it.
func (b *backend) holdsText(ctx context.Context, d store.PersonDecision) (string, error) {
	if key, ok := plan.HeldQuestionTicket(d); ok {
		if plan.PlansAgain(d) {
			return fmt.Sprintf(" The architect places %s in the plan again with your answer in its brief.", key), nil
		}
		return fmt.Sprintf(" %s stays out of the run.", key), nil
	}
	var back []string
	var out strings.Builder
	for _, key := range d.Hold {
		other, held, err := b.heldByAnother(ctx, d.ID, key)
		if err != nil {
			return "", err
		}
		if held {
			fmt.Fprintf(&out, " %s stays held: it still waits for decision %d.", key, other)
			continue
		}
		back = append(back, key)
	}
	if len(back) > 0 {
		fmt.Fprintf(&out, " %s goes back in the queue with your answer as its builder's note.", strings.Join(back, ", "))
	}
	return out.String(), nil
}

// heldByAnother is the open decision other than id that holds key, if one
// does.
func (b *backend) heldByAnother(ctx context.Context, id int64, key string) (int64, bool, error) {
	ds, err := b.st.TicketPersonDecisions(ctx, key)
	if err != nil {
		return 0, false, err //nolint:wrapcheck // store errors say what failed
	}
	for _, o := range ds {
		if o.ID != id && o.State == store.PersonDecisionOpen && o.AppliedAt.IsZero() && slices.Contains(o.Hold, key) {
			return o.ID, true, nil
		}
	}
	return 0, false, nil
}

// endedOnHolds reports whether run r stopped only because it ran out of
// work, leaving held a ticket d holds: its end says it left planned
// tickets not done, not that a person or a failure stopped it. Other
// tickets it left need not wait for a decision: a run can end with one ticket
// held for none beside another held for decision d, so the answer to d
// was never applied.
func (b *backend) endedOnHolds(ctx context.Context, r store.Run, d store.PersonDecision) (bool, error) {
	if r.State != store.RunStopped {
		return false, nil
	}
	evs, err := b.st.ListSubjectEvents(ctx, r.ID, "run", api.EventRunEnded)
	if err != nil || len(evs) == 0 {
		return false, err //nolint:wrapcheck // store errors say what failed
	}
	if !strings.Contains(evs[len(evs)-1].Body, errUnfinished.Error()) {
		return false, nil
	}
	l, err := leftOvers(ctx, b.st, r.ID)
	if err != nil {
		return false, err
	}
	held := slices.ContainsFunc(l.open, func(t store.Ticket) bool {
		return (t.State == scheduler.StateHeld || t.State == scheduler.StateStalled) && slices.Contains(d.Hold, t.Key)
	})
	return held, nil
}

// notApplied says, of d answered and not yet applied, that its run ended
// before applying it and the command that applies it; empty while a
// running run applies it, or afm applies it itself.
func (b *backend) notApplied(ctx context.Context, d store.PersonDecision) (string, error) {
	if d.State != store.PersonDecisionAnswered || !d.AppliedAt.IsZero() || d.RunID == 0 {
		return "", nil
	}
	if _, ok, err := b.repairOf(ctx, d.ID); err != nil || ok {
		return "", err
	}
	if _, running, err := b.applyingRun(ctx, d.ID); err != nil || running {
		return "", err
	}
	r, err := b.st.GetRun(ctx, d.RunID)
	if err != nil {
		return "", err //nolint:wrapcheck // store errors say what failed
	}
	if r.State == store.RunRunning {
		return "", nil
	}
	text := fmt.Sprintf("Run %d ended before it applied this answer, so it is not applied. ", r.ID)
	ok, _, err := continuable(ctx, b.st, r)
	if err != nil {
		return "", err
	}
	if ok {
		return text + fmt.Sprintf("Apply it with: afm run --continue %d", r.ID), nil
	}
	return text + fmt.Sprintf("A run that builds %s applies it: start one with afm run.", cmp.Or(strings.Join(d.Tickets, ", "), "its tickets in "+r.Repo)), nil
}
