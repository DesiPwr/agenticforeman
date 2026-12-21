package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The inbox once listed a ticket "ready to merge: afm merge KEY", and afm
// merge refused it for another ticket's contract. A pull request the
// inbox or Home would call ready is now first put through afm merge's own
// order check, so what they list ready merges with the command they show,
// and one that waits names the ticket it waits for.

// EventOverClaim is afm finding that a ticket's pull request changed none
// of the paths of a surface its plan said it consumes: the claim did not
// hold, and its merge is not held for that surface's writer. Its body is
// an overClaimBody, on the consumer.
const EventOverClaim = "contract_over_claim"

// overClaimBody is EventOverClaim's body: the surface, its writer the
// consumer no longer waits for, and the files the pull request changed.
type overClaimBody struct {
	Surface  string   `json:"surface"`
	Producer string   `json:"producer"`
	Files    []string `json:"files"`
}

// orderWait is why o's pull request, otherwise ready to merge, waits for
// another ticket to merge first, as afm merge would refuse it: "" when it
// may merge. A check that fails is logged and named as what it waits on,
// with the ticket afm could not read: afm merge would fail on it too.
// skipped are the producers it may merge without, as afm merge would name
// them.
func (b *backend) orderWait(ctx context.Context, o openPR) (producer, why string, skipped []string) {
	prs, err := b.cfg.PRs(o.repo())
	if err != nil {
		b.cfg.Log.Warn("open the repo to check a ready pull request's merge order", "ticket", o.ticket.Key, "err", err)
		return "", "", nil
	}
	done := b.outsideOf(trackerDone(b.cfg.Tracker, b.cfg.Pack.Statuses.Done))
	m, err := orderMerger(ctx, b.st, prs, done, o.run, o.ticket.Key, b.mergeSkip(ctx, o, mergeBy{}))
	if errors.Is(err, store.ErrNotFound) {
		return "", "", nil // a run with no plan merges in no order
	}
	var skips []merge.Skip
	if err == nil {
		skips, err = m.Order(ctx, o.run.ID, o.ticket.Key)
	}
	var wait *merge.OrderWait
	switch {
	case errors.As(err, &wait):
		return wait.Producer, wait.Why, nil
	case err != nil:
		b.cfg.Log.Warn("check a ready pull request's merge order", "ticket", o.ticket.Key, "err", err)
		return "", "afm could not check its merge order: " + err.Error(), nil
	}
	return "", "", skippedLines(skips)
}

// readyText is "ready to merge" as the inbox says it, naming the
// producers it merges without.
func readyText(skipped []string) string {
	if len(skipped) == 0 {
		return "ready to merge"
	}
	return "ready to merge; " + strings.Join(skipped, "; ")
}

// orderWaitText is an order wait as the inbox says it; a check that failed
// names no ticket.
func orderWaitText(producer, why string) string {
	if producer == "" {
		return "waits: " + why
	}
	return fmt.Sprintf("waits for %s to merge first: %s", producer, why)
}

// overClaimSkip drops, for o's merge, a writer whose surface o's pull
// request changed none of the paths of: o was said to consume it, and the
// claim did not hold, which is recorded once. A surface with no
// paths, or files that cannot be read, keep the wait.
func (b *backend) overClaimSkip(ctx context.Context, o openPR) func(merge.Producer) bool {
	return func(p merge.Producer) bool {
		if p.Surface == "" || o.plan == nil || o.ticket.PR == 0 {
			return false
		}
		files, ok := b.prFiles(ctx, o)
		if !ok || len(files) == 0 || !o.plan.Untouched(p.Surface, files) {
			return false
		}
		b.recordOverClaim(ctx, o, overClaimBody{Surface: p.Surface, Producer: p.Key, Files: files})
		return true
	}
}

// recordOverClaim records c once for o's ticket in its run; a failure is
// logged, and the claim still does not hold.
func (b *backend) recordOverClaim(ctx context.Context, o openPR, c overClaimBody) {
	evs, err := b.st.ListSubjectEvents(ctx, o.run.ID, o.ticket.Key, EventOverClaim)
	if err != nil {
		b.cfg.Log.Warn("read a ticket's over-claims", "ticket", o.ticket.Key, "err", err)
		return
	}
	if slices.ContainsFunc(evs, func(e store.Event) bool {
		var was overClaimBody
		return json.Unmarshal([]byte(e.Body), &was) == nil && was.Surface == c.Surface && was.Producer == c.Producer
	}) {
		return
	}
	body, err := json.Marshal(c)
	if err == nil {
		err = b.event(ctx, o.run.ID, EventOverClaim, o.ticket.Key, string(body))
	}
	if err != nil {
		b.cfg.Log.Warn("record an over-claim", "ticket", o.ticket.Key, "err", err)
		return
	}
	b.cfg.Log.Info("a pull request changed none of the paths of a surface it was said to consume: its merge is not held for it",
		"run", o.run.ID, "ticket", o.ticket.Key, "surface", c.Surface, "writer", c.Producer)
}
