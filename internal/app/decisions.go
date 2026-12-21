package app

import (
	"context"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// Decisions are every architect decision in a run, newest first, for the
// Decisions page: the store keeps them in the order they were made.
func (b *backend) Decisions(ctx context.Context, ref api.RunRef) ([]api.PlanDecision, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return nil, err
	}
	ds, err := b.st.ListDecisions(ctx, r.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	out := make([]api.PlanDecision, 0, len(ds))
	for _, d := range slices.Backward(ds) {
		out = append(out, toDecision(d))
	}
	return out, nil
}
