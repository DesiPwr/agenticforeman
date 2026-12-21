package e2eseed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The switches fixture: the pull requests earlier runs left open,
// for the Setup screen's flows to see each switch take effect on a real
// server. RerunOn's and RerunOff's were reviewed clean by afm, so a new run
// planning them takes them up and watches their CI, which the e2e fake
// GitHub reports failed; ReaskTicket's waits on review, its reviewer asked
// long ago, so the sweep asks again only while the switch says to.
const (
	RerunOn     = "DEV-1"
	RerunOff    = "DEV-2"
	ReaskTicket = "DEV-5"
)

// SwitchPRs are the pull request each fixture ticket has open.
var SwitchPRs = map[string]int{RerunOn: 7, RerunOff: 8, ReaskTicket: 9}

// SeedSwitches opens the store at path and leaves the switches fixture's
// runs in it. repo is the GitHub repo of the server's kept project.
func SeedSwitches(ctx context.Context, path, repo string) error {
	if path == "" || repo == "" {
		return errors.New("seed switches: a store and a repo are both needed")
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		return fmt.Errorf("seed switches: %w", err)
	}
	defer func() { _ = st.Close() }()
	s := seeder{st: st, repo: repo}
	for _, key := range []string{RerunOn, RerunOff} {
		if err := s.reviewedPR(ctx, key); err != nil {
			return fmt.Errorf("seed switches: %w", err)
		}
	}
	if err := s.askedLongAgo(ctx); err != nil {
		return fmt.Errorf("seed switches: %w", err)
	}
	return nil
}

// earlierPR is a stopped run that left key's pull request open.
func (s seeder) earlierPR(ctx context.Context, key string) (store.Run, error) {
	r, err := s.st.CreateRun(ctx, store.Run{Epic: "Earlier " + key, StartedBy: "e2e", State: store.RunStopped, Repo: s.repo})
	if err != nil {
		return store.Run{}, fmt.Errorf("create %s's earlier run: %w", key, err)
	}
	if err := s.approvedPlan(ctx, r.ID, plan.Ticket{Key: key}); err != nil {
		return store.Run{}, err
	}
	t := store.Ticket{RunID: r.ID, Key: key, Repo: s.repo, State: scheduler.StateReview, Branch: "afm/" + strings.ToLower(key), PR: SwitchPRs[key], Attempts: 1}
	if err := s.st.SaveTicket(ctx, t); err != nil {
		return store.Run{}, fmt.Errorf("save %s: %w", key, err)
	}
	return r, nil
}

// reviewedPR is key's pull request with afm's clean review of it, so a run
// taking it up waits on its CI rather than reviewing it again.
func (s seeder) reviewedPR(ctx context.Context, key string) error {
	r, err := s.earlierPR(ctx, key)
	if err != nil {
		return err
	}
	body, err := json.Marshal(review.Recorded{Started: time.Now().UTC(), Round: 1, Findings: []review.Finding{}})
	if err != nil {
		return fmt.Errorf("write %s's review: %w", key, err)
	}
	ev := store.Event{RunID: r.ID, Kind: review.EventReviewFindings, Subject: key, Body: string(body)}
	if _, err := s.st.AppendEvent(ctx, ev); err != nil {
		return fmt.Errorf("record %s's review: %w", key, err)
	}
	return nil
}

// askedLongAgo is ReaskTicket's pull request waiting on review, its
// reviewer asked two days ago.
func (s seeder) askedLongAgo(ctx context.Context) error {
	r, err := s.earlierPR(ctx, ReaskTicket)
	if err != nil {
		return err
	}
	pr := SwitchPRs[ReaskTicket]
	read := store.PRRead{Review: merge.ReviewRequired, Title: "feat: " + ReaskTicket, URL: fmt.Sprintf("https://github.com/%s/pull/%d", s.repo, pr)}
	if _, err := s.st.NotePRWaitRead(ctx, r.ID, ReaskTicket, pr, fmt.Sprintf("h%d", pr), store.PRWaitReview, "approval on GitHub", read); err != nil {
		return fmt.Errorf("record %s's wait: %w", ReaskTicket, err)
	}
	at := time.Now().Add(-48 * time.Hour)
	if _, err := s.st.MarkPRWaitAskedAt(ctx, r.ID, ReaskTicket, pr, []string{"carol"}, time.Time{}, at); err != nil {
		return fmt.Errorf("record %s's reviewer asked: %w", ReaskTicket, err)
	}
	return nil
}
