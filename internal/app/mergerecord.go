package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// recordedMerge is one afm merge of o's pull request, recorded on its
// ticket: the request, then merged with the commit or refused with the
// reason (an unknown outcome keeps its own event). A pull request GitHub
// reads as merged is reported merged when an earlier afm merge of it asked
// GitHub to merge it and was not refused, so a second call, or one that
// lost a race with another, says what afm did rather than a refusal.
func (b *backend) recordedMerge(ctx context.Context, o openPR, prs pullRequests, by string,
	mergeIt func() (api.MergeResult, error),
) (api.MergeResult, error) {
	key, runID, pr := o.ticket.Key, o.run.ID, o.ticket.PR
	ours, err := b.afmAskedToMerge(ctx, runID, key, pr)
	if err != nil {
		return api.MergeResult{}, err
	}
	if err := b.event(ctx, runID, EventOperatorMergeRequested, key, fmt.Sprintf("asked to merge #%d%s", pr, byWho(by))); err != nil {
		return api.MergeResult{}, err
	}
	res, err := mergeIt()
	switch {
	case errors.Is(err, merge.ErrAlreadyMerged) && ours:
		return b.mergedEarlier(ctx, o, prs, by)
	case err == nil, res.Commit != "", errors.Is(err, merge.ErrUnknown):
		// Merged (and recorded by mergePR), or unknown with its own event.
		return res, err
	}
	return res, errors.Join(err, b.event(ctx, runID, EventOperatorMergeRefused, key, fmt.Sprintf("refused #%d: %s", pr, refusal(err))))
}

// refusal is the reason in a refused merge's error, without the API's
// status that prefixes it.
func refusal(err error) string {
	return strings.TrimPrefix(err.Error(), api.ErrConflict.Error()+": ")
}

func byWho(by string) string {
	if by == "" {
		return ""
	}
	return " by " + by
}

// mergedEarlier reports o's pull request, merged by an earlier afm merge,
// as merged now, and records it with the commit GitHub has.
func (b *backend) mergedEarlier(ctx context.Context, o openPR, prs pullRequests, by string) (api.MergeResult, error) {
	p, err := prs.Pull(ctx, o.ticket.PR)
	if err != nil {
		return api.MergeResult{}, apiErr(err)
	}
	if p.State != github.Merged {
		return api.MergeResult{}, fmt.Errorf("%w: %s's pull request #%d reads %s again", api.ErrConflict, o.ticket.Key, p.Number, p.State)
	}
	out := api.MergeResult{Ticket: o.ticket.Key, RunID: o.run.ID, PR: p.Number, Commit: p.MergeCommit, URL: p.URL}
	// The shape is EventOperatorMerged's, which the timeline and the
	// tracker read: who after ") by ", the commit after " as ".
	body := fmt.Sprintf("merged #%d (by an earlier afm merge)%s as %s", p.Number, byWho(by), p.MergeCommit)
	return out, b.event(ctx, o.run.ID, EventOperatorMerged, o.ticket.Key, body)
}

// afmAskedToMerge reports whether an earlier afm merge of key asked to merge
// pull request pr and was not refused: it merged, its outcome is unknown,
// or it is still under way.
func (b *backend) afmAskedToMerge(ctx context.Context, runID int64, key string, pr int) (bool, error) {
	evs, err := b.st.ListSubjectEvents(ctx, runID, key, EventOperatorMergeRequested, EventOperatorMergeRefused, EventOperatorMerged)
	if err != nil {
		return false, err //nolint:wrapcheck // store errors say what failed
	}
	asked := false
	for _, e := range evs {
		if eventPR(e) != pr {
			continue
		}
		asked = e.Kind != EventOperatorMergeRefused
	}
	return asked, nil
}

// eventPR is the pull request a merge event names, "#8" in its body; 0
// when it names none.
func eventPR(e store.Event) int {
	_, rest, ok := strings.Cut(e.Body, "#")
	if !ok {
		return 0
	}
	end := strings.IndexFunc(rest, func(r rune) bool { return r < '0' || r > '9' })
	if end < 0 {
		end = len(rest)
	}
	n, _ := strconv.Atoi(rest[:end])
	return n
}

// unconfirmedMerge is a merge the person was not asked to confirm, as its
// pull request was not ready when afm merge checked it: it merges nothing,
// and refuses with what the pull request waits on now, already merged
// only when GitHub reads it so.
func (b *backend) unconfirmedMerge(ctx context.Context, o openPR, prs pullRequests) (api.MergeResult, error) {
	key := o.ticket.Key
	p, err := prs.Pull(ctx, o.ticket.PR)
	if err != nil {
		return api.MergeResult{}, apiErr(err)
	}
	if p.State == github.Merged {
		return api.MergeResult{}, fmt.Errorf("%w: merge %s: %w: pull request %d: %w", api.ErrConflict, key, merge.ErrRefused, p.Number, merge.ErrAlreadyMerged)
	}
	view := b.mergeView(ctx, o)
	if view.Ready || view.MarksReady {
		return api.MergeResult{}, fmt.Errorf("%w: %s's pull request #%d is ready now but was not confirmed; run afm merge again to confirm it",
			api.ErrConflict, key, p.Number)
	}
	return api.MergeResult{}, fmt.Errorf("%w: %s's pull request #%d cannot merge: %s", api.ErrConflict, key, p.Number, strings.Join(view.Waits, "; "))
}
