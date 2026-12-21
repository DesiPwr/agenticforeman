package filetracker

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// FindQuestion is the lowest-numbered ticket not in a done status, in
// q.Project when set, whose description has marker's line.
func (t *Tracker) FindQuestion(_ context.Context, q tracker.Query, marker string) (tracker.Ticket, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	all, err := t.readAll()
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("find question %s: %w", marker, err)
	}
	line := tracker.MarkerLine(marker)
	var found *ticket
	for _, tk := range all {
		if slices.Contains(t.cfg.Done, tk.status) || (q.Project != "" && tk.project != q.Project) {
			continue
		}
		if !slices.Contains(strings.Split(tk.description, "\n"), line) {
			continue
		}
		if found == nil || tk.number < found.number {
			found = &tk
		}
	}
	if found == nil {
		return tracker.Ticket{}, fmt.Errorf("find question %s: %w", marker, tracker.ErrNotFound)
	}
	return t.toTicket(*found), nil
}
