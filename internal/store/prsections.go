package store

import (
	"context"
	"fmt"
	"strings"
)

// PRSection is a section of a ticket's pull request description its
// builder wrote in run RunID. Sections are kept per ticket rather than per
// run: the pull request outlives the run that opened it.
type PRSection struct {
	RunID     int64
	TicketKey string
	Heading   string
	Markdown  string
}

// SetPRSection keeps sec, replacing the ticket's section of the same
// heading, whatever its case, where it has one; that section keeps its
// place.
func (s *Store) SetPRSection(ctx context.Context, sec PRSection) error {
	what := fmt.Sprintf("set the pull request section %q of %s", sec.Heading, sec.TicketKey)
	if strings.TrimSpace(sec.TicketKey) == "" || strings.TrimSpace(sec.Heading) == "" || strings.TrimSpace(sec.Markdown) == "" {
		return fmt.Errorf("%s: a ticket, a heading and its text are required", what)
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO pr_sections (ticket_key, run_id, heading, markdown, updated_at) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (ticket_key, heading) DO UPDATE SET run_id = excluded.run_id, heading = excluded.heading,
		 markdown = excluded.markdown, updated_at = excluded.updated_at`,
		sec.TicketKey, sec.RunID, sec.Heading, sec.Markdown, s.stamp())
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// PRSections are key's sections, in the order first written.
func (s *Store) PRSections(ctx context.Context, key string) ([]PRSection, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list the pull request sections of %s", key),
		func(sc scanner) (PRSection, error) {
			p := PRSection{TicketKey: key}
			err := sc.Scan(&p.RunID, &p.Heading, &p.Markdown)
			return p, err //nolint:wrapcheck // queryAll says what failed
		},
		`SELECT run_id, heading, markdown FROM pr_sections WHERE ticket_key = ? ORDER BY rowid`, key)
}
