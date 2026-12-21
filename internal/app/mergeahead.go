package app

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
)

// EventMergedAheadOfOrder is a person merging a ticket ahead of its merge
// order with afm merge --ahead-of-order: its body says who, why and the
// tickets it merged before.
const EventMergedAheadOfOrder = "merged_ahead_of_order"

// mergeBy is how a person merges a pull request: with method, or the
// repo's own when empty, as by, and ahead, when set, why they merge it
// ahead of its merge order.
type mergeBy struct {
	method, by, ahead string
}

// mergeSkip drops the producers o's merge does not wait for: every one
// when a person merges it ahead of its merge order, else those whose
// surface it only adds to (besideSkip) and those whose surface its pull
// request never touched (overClaimSkip).
func (b *backend) mergeSkip(ctx context.Context, o openPR, m mergeBy) func(merge.Producer) bool {
	if m.ahead != "" {
		return func(merge.Producer) bool { return true }
	}
	beside, over := b.besideSkip(ctx, o), b.overClaimSkip(ctx, o)
	return func(p merge.Producer) bool { return beside(p) || over(p) }
}

// aheadBody is EventMergedAheadOfOrder's body.
type aheadBody struct {
	By      string   `json:"by"`
	Why     string   `json:"why"`
	AheadOf []string `json:"ahead_of"`
}

// unmergedProducers are the tickets o merges after by its plan that have
// not merged, read only for a merge ahead of the order: those it goes
// ahead of. One afm never built may have merged, which only the tracker
// knows; it is named all the same.
func (b *backend) unmergedProducers(ctx context.Context, o openPR, m mergeBy) []string {
	if m.ahead == "" {
		return nil
	}
	var out []string
	for _, p := range producers(o) {
		t, err := b.st.LatestTicket(ctx, p.Key)
		if err == nil && t.State == scheduler.StateDone {
			continue
		}
		out = append(out, p.Key)
	}
	return out
}

// recordAhead records that a person merged o ahead of its merge order, of
// the tickets aheadOf; nothing for a merge in order. The tickets it went
// ahead of merge later as normal: they never waited on it.
func (b *backend) recordAhead(ctx context.Context, o openPR, m mergeBy, aheadOf []string) error {
	if m.ahead == "" {
		return nil
	}
	body, err := json.Marshal(aheadBody{By: m.by, Why: m.ahead, AheadOf: aheadOf})
	if err != nil {
		return fmt.Errorf("encode a merge ahead of the order: %w", err)
	}
	b.cfg.Log.Info("a person merged a ticket ahead of its merge order", "run", o.run.ID, "ticket", o.ticket.Key,
		"by", m.by, "why", m.ahead, "ahead_of", aheadOf)
	return b.event(ctx, o.run.ID, EventMergedAheadOfOrder, o.ticket.Key, string(body))
}
