package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// MarkDecisionApplied records that a person already carried out an answered
// decision's answer by hand, with who and their note, so afm never applies
// it: every run reads only answers not yet applied. One still open, or
// applied already, is refused.
func (b *backend) MarkDecisionApplied(ctx context.Context, id int64, o api.AppliedOptions) (api.PersonDecision, error) {
	d, err := b.st.MarkPersonDecisionAppliedByHand(ctx, id, o.By, o.Note)
	switch {
	case errors.Is(err, store.ErrClosed):
		return api.PersonDecision{}, fmt.Errorf("%w: %w", api.ErrConflict, err)
	case err != nil:
		return api.PersonDecision{}, apiErr(err)
	}
	b.cfg.Log.Info("decision marked applied by hand", "decision", id, "by", o.By, "note", o.Note)
	return toPersonDecision(d), nil
}
