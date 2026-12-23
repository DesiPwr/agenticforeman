package scheduler

import (
	"context"
	"errors"

	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// StepRecorder keeps the time of each step of a ticket's build.
// It is optional on the Store: *store.Store is one, and a Store that is
// not keeps no step times.
type StepRecorder interface {
	BeginTicketStep(ctx context.Context, st store.TicketStep) (store.TicketStep, error)
	EndTicketSteps(ctx context.Context, runID int64, ticket, outcome string) error
}

// step begins the named step of the job's ticket on the conductor, ending
// the one before it. Only the conductor builds through this path; a
// worker reports its own steps. A failure to record is logged: the build
// goes on without its time.
func (j *job) step(ctx context.Context, step string) {
	rec, ok := j.s.d.Store.(StepRecorder)
	if !ok {
		return
	}
	_, err := rec.BeginTicketStep(context.WithoutCancel(ctx), store.TicketStep{
		RunID: j.s.cfg.RunID, Ticket: j.t.Key, Repo: j.s.repoOf(j.t.Key), Machine: Conductor, Step: step,
	})
	if err != nil {
		j.s.log.Warn("record the step's start", "ticket", j.t.Key, "step", step, "err", err)
	}
}

// endSteps ends the job's open step: done when the build opened or found
// its pull request, or changed no file and needs none, stopped otherwise.
func (j *job) endSteps(ctx context.Context, err error) {
	rec, ok := j.s.d.Store.(StepRecorder)
	if !ok {
		return
	}
	outcome := store.StepDone
	var none *ship.NoChange
	if err != nil && !errors.As(err, &none) {
		outcome = store.StepStopped
	}
	if err := rec.EndTicketSteps(context.WithoutCancel(ctx), j.s.cfg.RunID, j.t.Key, outcome); err != nil {
		j.s.log.Warn("record the steps' end", "ticket", j.t.Key, "err", err)
	}
}
