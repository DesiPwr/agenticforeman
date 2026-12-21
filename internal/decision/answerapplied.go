package decision

import (
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// AppliedStore is what answering as applied needs of the store.
// *store.Store is one.
type AppliedStore interface {
	Store
	AnswerPersonDecisionApplied(ctx context.Context, id int64, option int, note, by string) (store.PersonDecision, error)
}

// AnswerAsApplied answers open decision id with its recommended option and
// marks it applied, both by by with note, as a resume that goes past the
// decision does. The answer is recorded and the asker told, as
// Answer does, but no run applies it: the person has carried it out. One
// no longer open is refused with an error wrapping store.ErrClosed.
func AnswerAsApplied(ctx context.Context, st AppliedStore, id int64, note, by string) (store.PersonDecision, error) {
	d, err := st.PersonDecisionByID(ctx, id)
	if err != nil {
		return store.PersonDecision{}, err //nolint:wrapcheck // store errors say what failed
	}
	if d.Recommended < 1 || d.Recommended > len(d.Options) {
		return store.PersonDecision{}, fmt.Errorf("decision %d recommends none of its options to answer it with: %w", id, ErrNoSuchOption)
	}
	d, err = st.AnswerPersonDecisionApplied(ctx, id, d.Recommended, note, by)
	if err != nil {
		return store.PersonDecision{}, err //nolint:wrapcheck // as above
	}
	if err := appendEvent(ctx, st, EventAnswered, d, ViaAfm); err != nil {
		return d, err
	}
	return d, tell(ctx, st, d)
}
