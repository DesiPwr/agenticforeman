package app

import (
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// trackerStatuses reads keys' tracker statuses in one keyed listing, which
// a tracker reads in batches rather than a call a ticket: a sweep reading
// every done ticket one by one spent Linear's hourly allowance on a large
// run. A key the tracker cannot read is missing from the map.
func (b *backend) trackerStatuses(ctx context.Context, tr readyLister, keys []string) (map[string]string, error) {
	out := map[string]string{}
	if len(keys) == 0 {
		return out, nil
	}
	p := b.cfg.Pack
	set, err := tr.ListReady(ctx, tracker.Query{Team: p.Tracker.Team, State: p.Statuses.Ready, Keys: keys})
	if err != nil {
		return nil, fmt.Errorf("read %d tickets' statuses: %w", len(keys), err)
	}
	for _, t := range setTickets(set) {
		out[t.Key] = t.Status
	}
	for _, h := range set.LeftOut {
		if h.Reason != tracker.ReasonUnreadable {
			out[h.Key] = h.Status
		}
	}
	return out, nil
}
