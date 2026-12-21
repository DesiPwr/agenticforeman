package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventSurfaceRecord records, after afm merges a ticket, the surfaces its
// plan said it would produce against the files its pull request changed.
// Its body is a plan.SurfaceOutcome, on the merged ticket.
const EventSurfaceRecord = "surface_record"

// recordSurfaces records o's claims against its pull request's files once
// it is merged. A run with no plan, or a ticket the plan does not hold,
// has none; files that cannot be read are logged, and the merge stands.
func (b *backend) recordSurfaces(ctx context.Context, o openPR, prs pullRequests) error {
	if o.plan == nil {
		return nil
	}
	files, err := prs.ChangedFiles(ctx, o.ticket.PR)
	if err != nil {
		b.cfg.Log.Warn("read a merged pull request's files for the surface record", "ticket", o.ticket.Key, "err", err)
		return nil
	}
	rec, ok := plan.RecordSurfaces(*o.plan, o.ticket.Key, files)
	if !ok {
		return nil
	}
	rec.Run, rec.PR, rec.Repo = o.run.ID, o.ticket.PR, cmp.Or(rec.Repo, o.repo())
	body, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("record %s's surfaces: %w", o.ticket.Key, err)
	}
	return b.event(ctx, o.run.ID, EventSurfaceRecord, o.ticket.Key, string(body))
}

// surfaceRecord is every merge's surface record in repo, newest run first,
// from at most maxRecordRuns runs; a run other than skip.
func surfaceRecord(ctx context.Context, st *store.Store, repo string, skip int64) ([]plan.SurfaceOutcome, error) {
	runs, err := st.AllRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("read runs for the surface record: %w", err)
	}
	out := []plan.SurfaceOutcome{}
	read := 0
	for _, r := range runs {
		if r.ID == skip || read >= maxRecordRuns {
			continue
		}
		evs, err := st.ListKindEvents(ctx, r.ID, EventSurfaceRecord)
		if err != nil {
			return nil, fmt.Errorf("read run %d's surface record: %w", r.ID, err)
		}
		found := false
		for _, e := range evs {
			var o plan.SurfaceOutcome
			if json.Unmarshal([]byte(e.Body), &o) != nil || !strings.EqualFold(o.Repo, repo) {
				continue
			}
			out, found = append(out, o), true
		}
		if found {
			read++
		}
	}
	return out, nil
}

// SurfaceAccuracy is how well the plans of repo predicted what its merged
// pull requests touched: claims made, claims touched, their ratio, and
// each merge's record.
func (b *backend) SurfaceAccuracy(ctx context.Context, repo string) (api.SurfaceAccuracy, error) {
	record, err := surfaceRecord(ctx, b.st, repo, 0)
	if err != nil {
		return api.SurfaceAccuracy{}, err
	}
	made, touched := plan.SurfaceAccuracy(record)
	out := api.SurfaceAccuracy{Repo: repo, Claims: made, Touched: touched, Records: make([]api.SurfaceRecord, len(record))}
	if made > 0 {
		out.Accuracy = float64(touched) / float64(made)
	}
	for i, o := range record {
		out.Records[i] = api.SurfaceRecord{Run: o.Run, Ticket: o.Ticket, PR: o.PR, Claimed: o.Claimed, Touched: o.Touched,
			Untouched: o.Untouched, Unmapped: o.Unmapped}
	}
	return out, nil
}
