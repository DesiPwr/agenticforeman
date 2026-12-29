package app

import (
	"context"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// sentBackRecords is what afm keeps of a ticket's work being sent back.
type sentBackRecords interface {
	ListResumes(ctx context.Context, key string) ([]store.Resume, error)
	TicketPersonDecisions(ctx context.Context, key string) ([]store.PersonDecision, error)
}

// sentBackAt is when key was last sent back to be built: a tester bounced
// it, or a build of it changed no file. A merge made before then did not
// deliver what is asked for now, so it must not finish the ticket. Zero
// when it never was.
func sentBackAt(ctx context.Context, st sentBackRecords, key string) (time.Time, error) {
	var at time.Time
	resumes, err := st.ListResumes(ctx, key)
	if err != nil {
		return at, err //nolint:wrapcheck // store errors say what failed
	}
	for _, r := range resumes {
		// Only a tester's bounce carries a round.
		if r.Round > 0 && r.CreatedAt.After(at) {
			at = r.CreatedAt
		}
	}
	decisions, err := st.TicketPersonDecisions(ctx, key)
	if err != nil {
		return at, err //nolint:wrapcheck // as above
	}
	for _, d := range decisions {
		if scheduler.NoChangeDecision(d) && d.CreatedAt.After(at) {
			at = d.CreatedAt
		}
	}
	return at, nil
}

// countsFrom is since, or when key was sent back if that is later.
func countsFrom(ctx context.Context, st sentBackRecords, key string, since time.Time) (time.Time, error) {
	back, err := sentBackAt(ctx, st, key)
	if back.After(since) {
		return back, err
	}
	return since, err
}
