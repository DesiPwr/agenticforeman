package scheduler

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventReviewAgain says a run took up a ticket's open pull request whose
// latest afm review is not clean, or that afm never reviewed, and builds
// it again on its branch so the gate reviews it. Its body is a
// reviewAgainBody.
const EventReviewAgain = "review_again"

type reviewAgainBody struct {
	PR      int    `json:"pr"`
	FromRun int64  `json:"from_run"`
	Why     string `json:"why"`
}

// waitOrReview takes up the ticket's open pull request c left: the run
// waits on it when afm's latest review of it is clean, as it would had it
// just opened it, and else builds it again so the gate reviews it. waits
// says it waits on it.
func (s *Scheduler) waitOrReview(ctx context.Context, l *loop, key string, c *carried) (waits bool) {
	if why := s.unreviewed(ctx, c.run, key); why != "" {
		s.reviewAgain(ctx, l, key, c, why)
		return false
	}
	s.takeUpPR(ctx, l, key, c)
	return true
}

// unreviewed says why the ticket's open pull request, as run runID left
// it, has no clean afm review to go on: its latest review left a must-fix
// or could not run in full, or there is none. "" when it is clean. A store
// that cannot be read counts as clean, so the pull request is waited on as
// before.
func (s *Scheduler) unreviewed(ctx context.Context, runID int64, key string) string {
	evs, err := s.d.Store.ListSubjectEvents(ctx, runID, key, review.EventReviewFindings)
	if err != nil {
		s.log.Warn("read the ticket's afm reviews", "ticket", key, "run", runID, "err", err)
		return ""
	}
	if len(evs) == 0 {
		return "afm has no review of it"
	}
	var r review.Recorded
	if err := json.Unmarshal([]byte(evs[len(evs)-1].Body), &r); err != nil {
		s.log.Warn("read the ticket's latest afm review", "ticket", key, "run", runID, "err", err)
		return ""
	}
	if r.Incomplete != "" {
		return "afm's latest review could not run in full: " + r.Incomplete
	}
	must := 0
	for _, f := range r.Findings {
		if f.Severity == review.MustFix {
			must++
		}
	}
	switch {
	case must == 1:
		return "afm's latest review left 1 must-fix finding"
	case must > 1:
		return fmt.Sprintf("afm's latest review left %d must-fix findings", must)
	}
	return ""
}

// reviewAgain builds again, on its branch and toward its open pull request,
// a ticket whose pull request the run would wait on but whose latest afm
// review is not clean: waiting would leave it a draft for good, as nothing
// marks it ready until a review is clean.
func (s *Scheduler) reviewAgain(ctx context.Context, l *loop, key string, c *carried, why string) {
	body, err := json.Marshal(reviewAgainBody{PR: c.pr, FromRun: c.run, Why: why})
	if err != nil {
		s.log.Warn("encode a review again", "ticket", key, "err", err)
	} else {
		s.appendEvent(ctx, store.Event{Kind: EventReviewAgain, Subject: key, Body: string(body)})
	}
	s.log.Info("builds its open pull request again so afm reviews it", "ticket", key, "pr", c.pr, "why", why)
	s.continueBuild(ctx, l, key, c)
}
