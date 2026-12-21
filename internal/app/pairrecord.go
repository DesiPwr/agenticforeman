package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// maxRecordRuns bounds how many earlier runs of a repo a plan reads the
// records of, newest first, so planning stays quick in a long-used store.
const maxRecordRuns = 20

// runRecord is a run's record of its plan's pairs, from the
// files each ticket changed and the conflicts its base updates met, as
// the run's events keep them. A run with no plan has none.
func runRecord(p *plan.Plan, evs []store.Event) []plan.PairOutcome {
	if p == nil {
		return nil
	}
	return plan.RecordPairs(*p, scheduler.TicketChanges(evs))
}

// earlierRecord is the records of the earlier runs of r's repo, newest
// first, each pair marked with its run, for r's plan to learn from.
func earlierRecord(ctx context.Context, st *store.Store, r store.Run) ([]plan.PairOutcome, error) {
	runs, err := st.AllRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("read earlier runs for the plan's record: %w", err)
	}
	var out []plan.PairOutcome
	read := 0
	for _, e := range runs {
		if e.ID == r.ID || !strings.EqualFold(e.Repo, r.Repo) || read >= maxRecordRuns {
			continue
		}
		saved, err := st.GetPlan(ctx, e.ID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read run %d's plan for the record: %w", e.ID, err)
		}
		p, err := plan.Load(saved.Body)
		if err != nil {
			continue // a plan that no longer reads teaches nothing
		}
		evs, err := st.ListKindEvents(ctx, e.ID, scheduler.RecordEventKinds...)
		if err != nil {
			return nil, fmt.Errorf("read run %d's events for the record: %w", e.ID, err)
		}
		read++
		for _, o := range runRecord(&p, evs) {
			o.Run = e.ID
			out = append(out, o)
		}
	}
	return out, nil
}

// apiPairs are the record as the API gives it; none is [].
func apiPairs(record []plan.PairOutcome) []api.PairOutcome {
	out := make([]api.PairOutcome, len(record))
	for i, o := range record {
		out[i] = api.PairOutcome{Tickets: o.Tickets, Held: o.Held, Hold: o.Hold, Surface: o.Surface, Overlapped: o.Overlapped,
			Files: o.Files, Conflicted: o.Conflicted, Conflicts: o.Conflicts, Resolved: o.Resolved, OverClaim: o.OverClaim, Consumer: o.Consumer}
	}
	return out
}
