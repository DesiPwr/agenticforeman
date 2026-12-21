package filetracker

import (
	"context"
	"slices"
)

// Statuses lists the configured statuses. A directory holds one team's
// tickets, so team is not looked at.
func (t *Tracker) Statuses(_ context.Context, _ string) ([]string, error) {
	return slices.Clone(t.cfg.Statuses), nil
}
