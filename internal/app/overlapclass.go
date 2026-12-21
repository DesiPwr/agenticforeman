package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

var _ api.OverlapClasser = (*backend)(nil)

// ClassOverlap records an operator's class of one overlap of a run's plan,
// keeping the plan's approval, with the operator its source. A
// running run applies it at its next look, so a ticket held only by that
// overlap starts; a stopped one builds with it when continued. A plan not
// classed yet is classed by the rule first. A pair the plan does not have
// on the surface is refused with an error wrapping api.ErrInvalid.
func (b *backend) ClassOverlap(ctx context.Context, ref api.RunRef, o api.OverlapOptions) (api.OverlapResult, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return api.OverlapResult{}, err
	}
	saved, err := b.st.GetPlan(ctx, r.ID)
	if err != nil {
		return api.OverlapResult{}, apiErr(err)
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return api.OverlapResult{}, err //nolint:wrapcheck // plan errors say what failed
	}
	p.ClassOverlaps()
	ov := plan.Overlap{Surface: o.Surface, Tickets: o.Tickets, Class: o.Class, Why: o.Why, Source: plan.OverlapByOperator, By: o.By}
	classed, err := p.WithOverlap(ov)
	if err != nil {
		return api.OverlapResult{}, fmt.Errorf("class the overlap in run %d: %w: %w", r.ID, api.ErrInvalid, err)
	}
	body, err := json.Marshal(classed)
	if err != nil {
		return api.OverlapResult{}, fmt.Errorf("record run %d's overlap: %w", r.ID, err)
	}
	ob, err := json.Marshal(ov)
	if err != nil {
		return api.OverlapResult{}, fmt.Errorf("record run %d's overlap: %w", r.ID, err)
	}
	if err := b.st.OverlapClassed(ctx, r.ID, string(body), strings.Join(o.Tickets, " "), string(ob)); err != nil {
		return api.OverlapResult{}, apiErr(err)
	}
	return api.OverlapResult{RunID: r.ID, Text: plan.OverlapsText(classed)}, nil
}

// askOnContinue is askOverlaps with the run's architect as the planner,
// asked only when o continues a run: a plan approved by an older afm is
// continued, never started afresh.
func askOnContinue(ctx context.Context, st *store.Store, runID int64, continues bool, p plan.Plan, arch scheduler.Architect, log *slog.Logger) plan.Plan {
	d, ok := arch.(plan.Decider)
	if !ok || !continues {
		return p
	}
	return askOverlaps(ctx, st, runID, p, d, log)
}

// askOverlaps asks the planner, as a run continues, how the tickets of the
// pairs its plan left unclassed touch their surface, for the pairs with a
// ticket not yet started, and records the classes it answers with the plan.
// A plan approved by an older afm recorded every shared surface as only
// changed, so the rule holds every such pair apart. The plan is returned as
// it is to build; a failure is logged and leaves the pairs held as before,
// to be asked again on the next continue.
func askOverlaps(ctx context.Context, st *store.Store, runID int64, p plan.Plan, d plan.Decider, log *slog.Logger) plan.Plan {
	if d == nil || p.OverlapsAsked {
		return p
	}
	tickets, err := st.ListTickets(ctx, runID)
	if err != nil {
		log.Warn("read which tickets started, to ask how overlapping tickets touch their surface", "run", runID, "err", err)
		return p
	}
	started := map[string]bool{}
	for _, t := range tickets {
		started[t.Key] = t.State != "" && t.State != scheduler.StateQueued
	}
	asked := p
	changed, err := asked.AskOverlaps(ctx, d, func(k string) bool { return started[k] })
	if err != nil {
		log.Warn("ask the planner how overlapping tickets touch their surface; the pairs stay held", "run", runID, "err", err)
		return p
	}
	if !asked.OverlapsAsked {
		return p
	}
	body, err := json.Marshal(asked)
	if err == nil {
		err = st.ClassedPlan(ctx, runID, string(body))
	}
	if err != nil {
		log.Warn("record the overlaps the planner classed", "run", runID, "err", err)
	}
	if changed {
		log.Info("overlaps classed from the planner's answers", "run", runID)
	}
	return asked
}
