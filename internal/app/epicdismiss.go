package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// DismissEpicChange closes one waiting change of an epic's document with a
// person's reason, applying nothing to the ledger or the tracker. A change
// of another epic's document wraps ErrNotFound, one decided already
// ErrConflict, and a blank reason ErrInvalid.
func (b *backend) DismissEpicChange(ctx context.Context, epic string, id int64, by, reason string) (api.EpicDismissal, error) {
	f, err := b.st.FollowByEpic(ctx, epic)
	if err != nil {
		return api.EpicDismissal{}, apiErr(err)
	}
	p, err := b.st.GetProposal(ctx, id)
	if err != nil {
		return api.EpicDismissal{}, apiErr(err)
	}
	d, err := b.st.GetIntake(ctx, p.DocID)
	if err != nil {
		return api.EpicDismissal{}, apiErr(err)
	}
	if d.Name != f.Name {
		return api.EpicDismissal{}, fmt.Errorf("%w: change %d is not of epic %s", api.ErrNotFound, id, epic)
	}
	if err := b.dismiss(ctx, epic, p, by, reason); err != nil {
		return api.EpicDismissal{}, err
	}
	return api.EpicDismissal{Epic: epic, Dismissed: []int64{id}}, nil
}

// DismissEpicChanges closes every waiting change of an epic's document,
// every version's, with a person's reason, applying nothing.
func (b *backend) DismissEpicChanges(ctx context.Context, epic, by, reason string) (api.EpicDismissal, error) {
	if strings.TrimSpace(reason) == "" {
		return api.EpicDismissal{}, fmt.Errorf("%w: a dismissal needs a reason", api.ErrInvalid)
	}
	f, err := b.st.FollowByEpic(ctx, epic)
	if err != nil {
		return api.EpicDismissal{}, apiErr(err)
	}
	docs, err := b.epicDocs(ctx, f)
	if err != nil {
		return api.EpicDismissal{}, err
	}
	out := api.EpicDismissal{Epic: epic, Dismissed: []int64{}}
	for _, d := range docs {
		ids, err := b.dismissDoc(ctx, d, by, reason)
		out.Dismissed = append(out.Dismissed, ids...)
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

// dismissDoc closes every waiting change of one version and records that it
// is decided, returning the changes closed.
func (b *backend) dismissDoc(ctx context.Context, d store.IntakeDoc, by, reason string) ([]int64, error) {
	ps, err := b.st.IntakeProposals(ctx, d.ID)
	if err != nil {
		return nil, apiErr(err)
	}
	var ids []int64
	for _, p := range ps {
		if p.State != store.ProposalProposed {
			continue
		}
		if err := b.dismiss(ctx, d.Epic, p, by, reason); err != nil {
			return ids, err
		}
		ids = append(ids, p.ID)
	}
	said := fmt.Sprintf("dismissed %s v%s: %s", d.Name, d.Version, reason)
	return ids, b.markDecided(ctx, d, by, said)
}

func (b *backend) dismiss(ctx context.Context, epic string, p store.IntakeProposal, by, reason string) error {
	if err := b.st.DismissProposal(ctx, p.ID, by, reason); err != nil {
		return intakeErr(err)
	}
	b.cfg.Log.Info("change dismissed", "epic", epic, "change", p.ID, "by", by, "reason", reason)
	return nil
}

// closeSettledProposals closes, as superseded, the open new-ticket
// proposals whose clauses a ticket already carries or the ledger marks
// nothing to build or deferred: ones left open before drafting closed them
// itself. Once run it finds nothing more, so running it as the server
// starts makes it a one-off clean-up.
func (b *backend) closeSettledProposals(ctx context.Context) {
	closed, err := b.st.SupersedeSettledProposals(ctx)
	for _, p := range closed {
		b.cfg.Log.Info("closed a proposal its clause's ticket or ledger mark supersedes", "change", p.ID, "intake", p.DocID, "reason", p.Reason)
	}
	if err != nil {
		b.cfg.Log.Error("close proposals whose clauses are settled", "err", err)
	}
}
