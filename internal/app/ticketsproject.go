package app

import (
	"cmp"
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// ticketsProject is the tracker project a run of q's picked tickets is
// under: q's own when it names one, else the one every picked ticket is
// filed under (its project, or the epic it sits under), "" when they do not
// share one or none are picked. A person building one ticket then need not
// look up its epic.
func ticketsProject(ctx context.Context, tr readyLister, q tracker.Query) (string, error) {
	if q.Project != "" || !q.Keyed() {
		return q.Project, nil
	}
	set, err := tr.ListReady(ctx, q)
	if err != nil {
		return "", fmt.Errorf("read the picked tickets' project: %w", err)
	}
	ts := setTickets(set)
	for _, h := range set.LeftOut {
		ts = append(ts, h.Ticket)
	}
	shared := ""
	for i, t := range ts {
		p := cmp.Or(t.Project, t.Parent)
		if p == "" || i > 0 && p != shared {
			return "", nil
		}
		shared = p
	}
	return shared, nil
}

// ticketsProject is the tracker project of a run of tickets in team, read
// from the tracker of the pack in packDir, as ticketsProject finds it.
func (b *backend) ticketsProject(ctx context.Context, packDir string, q tracker.Query) (string, error) {
	if q.Project != "" || !q.Keyed() {
		return q.Project, nil
	}
	p, err := b.packOf(ctx, packDir)
	if err != nil {
		return "", err
	}
	tr, err := b.cfg.Ready(p)
	if err != nil {
		return "", err
	}
	return ticketsProject(ctx, tr, q)
}
