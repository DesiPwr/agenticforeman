package app

import (
	"cmp"
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var _ api.ReadyLister = (*backend)(nil)

// ReadyTickets lists a kept project's tickets in its ready status, from
// its pack's tracker: those of epic, or of the project's own tracker
// project when epic is empty. The pack's ready status wins over the
// project's, as it does when a run starts.
func (b *backend) ReadyTickets(ctx context.Context, name, epic string) (api.ReadyList, error) {
	proj, err := b.Project(ctx, name)
	if err != nil {
		return api.ReadyList{}, err
	}
	p, err := b.packOf(ctx, proj.Pack)
	if err != nil {
		return api.ReadyList{}, err
	}
	o := proj.Options
	q := tracker.Query{Team: o.Team, Project: cmp.Or(epic, o.Project), State: cmp.Or(o.ReadyState, "Todo")}
	if p.Loaded() {
		q.State = p.Statuses.Ready
	}
	if q.Project == "" {
		return api.ReadyList{}, fmt.Errorf("project %s names no tracker project; give one to list: %w", name, api.ErrInvalid)
	}
	tr, err := b.cfg.Ready(p.ForRepo(o.GitHubRepo, o.Team))
	if err != nil {
		return api.ReadyList{}, err
	}
	set, err := tr.ListReady(ctx, q)
	if err != nil {
		return api.ReadyList{}, fmt.Errorf("list %s tickets in %s: %w", q.State, q.Project, err)
	}
	return readyList(q.Project, set), nil
}

func readyList(project string, set tracker.ReadySet) api.ReadyList {
	l := api.ReadyList{Project: project}
	for _, t := range set.Ready {
		l.Ready = append(l.Ready, api.ReadyTicket{Key: t.Key, Title: t.Title, URL: t.URL})
	}
	for _, t := range set.Blocked {
		l.Blocked = append(l.Blocked, api.ReadyTicket{Key: t.Key, Title: t.Title, URL: t.URL, BlockedBy: t.By})
	}
	for _, t := range set.Held {
		l.Held = append(l.Held, api.ReadyTicket{Key: t.Key, Title: t.Title, URL: t.URL, Reason: t.Reason})
	}
	return l
}
