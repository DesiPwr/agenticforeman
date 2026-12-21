package app

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
)

var _ api.ContractReleaser = (*backend)(nil)

// ReleaseContractWait records an operator's release of one ticket's wait
// on the contracts another writes, keeping the plan's approval,
// with the operator its source, as ClassOverlap records a class. The merge
// line and afm merge read it from the plan at once; a running run takes it
// into its own plan at its next look. A pair whose plan has no such wait is
// refused with an error wrapping api.ErrInvalid.
func (b *backend) ReleaseContractWait(ctx context.Context, ref api.RunRef, o api.ContractReleaseOptions) (api.OverlapResult, error) {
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
	rel := plan.ContractRelease{Ticket: o.Ticket, Writer: o.Writer, Why: o.Why, By: o.By}
	released, err := p.WithContractRelease(rel)
	if err != nil {
		return api.OverlapResult{}, fmt.Errorf("release the contract wait in run %d: %w: %w", r.ID, api.ErrInvalid, err)
	}
	body, err := json.Marshal(released)
	if err != nil {
		return api.OverlapResult{}, fmt.Errorf("record run %d's contract wait release: %w", r.ID, err)
	}
	rb, err := json.Marshal(released.ContractReleases[len(released.ContractReleases)-1])
	if err != nil {
		return api.OverlapResult{}, fmt.Errorf("record run %d's contract wait release: %w", r.ID, err)
	}
	if err := b.st.ContractWaitReleased(ctx, r.ID, string(body), o.Ticket+" "+o.Writer, string(rb)); err != nil {
		return api.OverlapResult{}, apiErr(err)
	}
	return api.OverlapResult{RunID: r.ID, Text: plan.ContractReleasesText(released)}, nil
}
