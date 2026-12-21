package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// ReviewWaiver is a person's waiver of one review finding on a ticket: every
// later review of the ticket, in any run, is given it and does not raise that
// finding as must-fix again. Waivers are kept per ticket, not per run, as a
// ticket is built again in new runs. Via says how the person gave it:
// "decision <id>" or "resume".
type ReviewWaiver struct {
	ID        int64
	RunID     int64
	TicketKey string
	File      string
	Rule      string
	Summary   string
	Note      string
	By        string
	Via       string
	CreatedAt time.Time
}

// AddReviewWaiver keeps w and returns it as stored. A waiver of the same
// ticket, file, rule and summary already kept is returned as it is, not
// added twice.
func (s *Store) AddReviewWaiver(ctx context.Context, w ReviewWaiver) (ReviewWaiver, error) {
	what := fmt.Sprintf("keep a review waiver on %s", w.TicketKey)
	for _, f := range []string{w.TicketKey, w.Summary, w.By, w.Via} {
		if strings.TrimSpace(f) == "" {
			return ReviewWaiver{}, fmt.Errorf("%s: a ticket, the finding's summary, who waived it and how are required", what)
		}
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO review_waivers (run_id, ticket_key, file, rule, summary, note, waived_by, via, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (ticket_key, file, rule, summary) DO NOTHING`,
		w.RunID, w.TicketKey, w.File, w.Rule, w.Summary, w.Note, w.By, w.Via, s.stamp())
	if err != nil {
		return ReviewWaiver{}, fmt.Errorf("%s: %w", what, err)
	}
	var kept ReviewWaiver
	var at string
	err = s.db.QueryRowContext(ctx,
		`SELECT id, run_id, ticket_key, file, rule, summary, note, waived_by, via, created_at FROM review_waivers
		 WHERE ticket_key = ? AND file = ? AND rule = ? AND summary = ?`, w.TicketKey, w.File, w.Rule, w.Summary).
		Scan(&kept.ID, &kept.RunID, &kept.TicketKey, &kept.File, &kept.Rule, &kept.Summary, &kept.Note, &kept.By, &kept.Via, &at)
	if err != nil {
		return ReviewWaiver{}, notFound(err, what)
	}
	kept.CreatedAt, err = parseTime(at)
	return kept, err
}

// ReviewWaivers are key's waivers, oldest first.
func (s *Store) ReviewWaivers(ctx context.Context, key string) ([]ReviewWaiver, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list the review waivers of %s", key),
		func(sc scanner) (ReviewWaiver, error) {
			var w ReviewWaiver
			var at string
			if err := sc.Scan(&w.ID, &w.RunID, &w.TicketKey, &w.File, &w.Rule, &w.Summary, &w.Note, &w.By, &w.Via, &at); err != nil {
				return ReviewWaiver{}, err //nolint:wrapcheck // queryAll says what failed
			}
			var err error
			w.CreatedAt, err = parseTime(at)
			return w, err
		},
		`SELECT id, run_id, ticket_key, file, rule, summary, note, waived_by, via, created_at FROM review_waivers
		 WHERE ticket_key = ? ORDER BY id`, key)
}
