package filetracker

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// ListReady reads every ticket in q.State (and q.Project, when set), or the
// tickets q picks by key, and sorts them into ready, blocked and held. Order is by priority, urgent first
// and no priority last, then by number. A file afm cannot read, or a blocker
// that does not exist, fails the whole list: skipping either could make a
// blocked ticket look ready.
func (t *Tracker) ListReady(_ context.Context, q tracker.Query) (tracker.ReadySet, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.checkTeam(q.Team); err != nil {
		return tracker.ReadySet{}, fmt.Errorf("list %s tickets: %w", q.State, err)
	}
	all, err := t.readAll()
	if err != nil {
		return tracker.ReadySet{}, fmt.Errorf("list %s tickets: %w", q.State, err)
	}
	picked := pick(all, q)
	cands := make([]tracker.Candidate, 0, len(picked))
	for _, tk := range picked {
		c := tracker.Candidate{Ticket: t.toTicket(tk)}
		for _, b := range tk.blockedBy {
			blocker, ok := all[b]
			if !ok {
				return tracker.ReadySet{}, fmt.Errorf("list %s tickets: %s is blocked by %s: %w", q.State, tk.key, b, tracker.ErrNotFound)
			}
			c.Blockers = append(c.Blockers, tracker.Blocker{Key: b, Done: slices.Contains(t.cfg.Done, blocker.status),
				Closed: slices.Contains(t.cfg.Closed, blocker.status)})
		}
		cands = append(cands, c)
	}
	if q.Keyed() {
		return tracker.ClassifyKeys(q.Keys, q.State, cands), nil
	}
	return tracker.Classify(cands), nil
}

// pick is the tickets q lists: those picked by key, in any status or
// project, or else those in q's status and project in priority order.
func pick(all map[string]ticket, q tracker.Query) []ticket {
	var picked []ticket
	if q.Keyed() {
		for _, k := range q.Keys {
			if tk, ok := all[k]; ok {
				picked = append(picked, tk)
			}
		}
		return picked
	}
	for _, tk := range all {
		if tk.status == q.State && (q.Project == "" || tk.project == q.Project) {
			picked = append(picked, tk)
		}
	}
	sort.SliceStable(picked, func(i, j int) bool {
		a, b := picked[i], picked[j]
		if ra, rb := rank(a.priority), rank(b.priority); ra != rb {
			return ra < rb
		}
		return a.number < b.number
	})
	return picked
}

func (t *Tracker) readAll() (map[string]ticket, error) {
	keys, err := t.keys()
	if err != nil {
		return nil, err
	}
	all := make(map[string]ticket, len(keys))
	for key := range keys {
		tk, err := t.read(key)
		if err != nil {
			return nil, err
		}
		all[key] = tk
	}
	return all, nil
}

// rank puts "no priority" (0) after low (4), as Linear does.
func rank(p int) int {
	if p == 0 {
		return 5
	}
	return p
}
