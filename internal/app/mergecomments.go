package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// openMover opens the tracker a merge's ticket is moved in, once.
func (m *merges) openMover() error {
	if m.mover != nil {
		return nil
	}
	open := m.b.cfg.Mover
	if open == nil {
		p := m.b.cfg.Pack
		open = func() (ticketMover, error) { return openServerTracker(p, os.Getenv, m.b.cfg.Linear, m.b.st) }
	}
	tr, err := open()
	if err != nil {
		return fmt.Errorf("open the tracker: %w", err)
	}
	m.mover = tr
	return nil
}

// keepMergeComments saves what ticket key said as the merge of pull request
// pr is recorded in run runID. A failure is logged and does not hold the
// merge up: a later bounce says it could not tell the comments apart.
func (m *merges) keepMergeComments(ctx context.Context, runID int64, key string, pr int) {
	err := m.openMover()
	if err == nil {
		err = scheduler.KeepMergeComments(ctx, m.b.st, m.mover, runID, key, pr)
	}
	if err != nil {
		m.b.cfg.Log.Warn("keep a merged ticket's comments", "ticket", key, "pr", pr, "err", err)
	}
}

// commentsSinceKept are the comments of all on d's ticket that it did not
// have when its merge was recorded, and false when none were kept then.
func (b *backend) commentsSinceKept(ctx context.Context, d done, all []tracker.Comment) ([]bounceComment, bool, error) {
	kept, err := b.st.MergeComments(ctx, d.ticket.Key, d.ticket.PR)
	if errors.Is(err, store.ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err //nolint:wrapcheck // store errors say what failed
	}
	// Counted, so a tester who repeats an earlier comment is still heard.
	before := map[store.SaidComment]int{}
	for _, c := range kept {
		before[store.SaidComment{Author: c.Author, Body: strings.TrimSpace(c.Body)}]++
	}
	return keptComments(all, func(c tracker.Comment) bool {
		said := store.SaidComment{Author: c.Author, Body: strings.TrimSpace(c.Body)}
		if before[said] == 0 {
			return true
		}
		before[said]--
		return false
	}), true, nil
}
