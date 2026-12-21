package app

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// replanHeld carries out afm resume --replan of a ticket its run's plan
// holds for a person, or one dropped from the run without being planned:
// the run has the architect place it again, as a ticket joining the run,
// with the note in its brief and no person answering its question.
// ok is false for any other ticket, which resumes as before.
func (b *backend) replanHeld(ctx context.Context, ref api.RunRef, key string, o api.ResumeOptions) (api.ResumeResult, bool, error) {
	r, t, err := b.resumedTicket(ctx, ref, key)
	if err != nil {
		return api.ResumeResult{}, false, err
	}
	p, err := b.approvedPlan(ctx, r.ID)
	if err != nil || p == nil || p.Planned(key) {
		return api.ResumeResult{}, false, err
	}
	why, held := p.Held(key)
	if !held && t.State != scheduler.StateDropped {
		return api.ResumeResult{}, false, nil
	}
	if r.State != store.RunRunning {
		if ok, _, err := continuable(ctx, b.st, r); err != nil || !ok {
			return api.ResumeResult{}, true, cmpErr(err, fmt.Errorf("run %d is %s and cannot be continued, so it cannot place %s again; plan a new run with it (afm plan --ticket %s): %w",
				r.ID, r.State, key, key, api.ErrConflict))
		}
	}
	body, err := json.Marshal(scheduler.ReplanAsked{By: o.By, Note: o.Note})
	if err != nil {
		return api.ResumeResult{}, true, fmt.Errorf("encode the replan of %s: %w", key, err)
	}
	if err := b.event(ctx, r.ID, scheduler.EventReplanAsked, key, string(body)); err != nil {
		return api.ResumeResult{}, true, err
	}
	placed := fmt.Sprintf("the architect places it in run %d's plan again at the run's next poll, as a ticket joining it", r.ID)
	if r.State != store.RunRunning {
		placed = fmt.Sprintf("the architect places it in run %d's plan again once the run is continued (afm run --continue %d)", r.ID, r.ID)
	}
	return api.ResumeResult{Ticket: key, RunID: r.ID, By: o.By, Note: o.Note, Reason: why, Placed: placed}, true, nil
}

// resumedTicket is the run and ticket a resume names; the latest run means
// the newest run that has it.
func (b *backend) resumedTicket(ctx context.Context, ref api.RunRef, key string) (store.Run, store.Ticket, error) {
	if ref == api.Latest {
		r, t, err := b.newestWith(ctx, key)
		return r, t, apiErr(err)
	}
	return b.ticket(ctx, ref, key)
}

// cmpErr is err when set, else other.
func cmpErr(err, other error) error {
	if err != nil {
		return err
	}
	return other
}
