package app

import (
	"context"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// resumeAnsweredHolds resumes, with the answer as its note, each ticket of
// a running run that afm held for a turn with no report while its builder
// waited on the architect or a person, whose answer came after the hold.
// an older afm held such tickets; now it waits
// for the answer, so this repairs those it left. A resumed ticket is no
// longer held, so a later start does not resume it again.
func (b *backend) resumeAnsweredHolds(ctx context.Context) {
	runs, err := b.st.ListRuns(ctx, store.RunRunning)
	if err != nil {
		b.cfg.Log.Error("read the running runs to resume answered holds", "err", err)
		return
	}
	for _, r := range runs {
		ts, err := b.st.ListTickets(ctx, r.ID)
		if err != nil {
			b.cfg.Log.Error("read a run's tickets to resume answered holds", "run", r.ID, "err", err)
			continue
		}
		for _, t := range ts {
			// A ticket a decision parked waits for a person, not an answer.
			if (t.State == scheduler.StateHeld || t.State == scheduler.StateStalled) && !scheduler.Parked(t) {
				b.resumeAnsweredHold(ctx, r.ID, t.Key)
			}
		}
	}
}

func (b *backend) resumeAnsweredHold(ctx context.Context, runID int64, key string) {
	answers, err := scheduler.AnsweredSinceHeld(ctx, b.st, runID, key)
	if err != nil {
		b.cfg.Log.Error("read a held ticket's answered requests", "run", runID, "ticket", key, "err", err)
		return
	}
	if len(answers) == 0 {
		return
	}
	// Confirmed: what it waited on is what was answered.
	o := api.ResumeOptions{By: "afm", Note: scheduler.AnswersNote(answers), Confirm: true}
	if _, err := b.Resume(ctx, api.RunRef(runID), key, o); err != nil {
		b.cfg.Log.Error("resume a ticket held before its answer came", "run", runID, "ticket", key, "err", err)
		return
	}
	b.cfg.Log.Info("resumed a ticket held before its answer came", "run", runID, "ticket", key)
}
