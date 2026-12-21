package commandtracker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// wireTicket is a ticket as the program sends it. Comments, Blocks and
// Related are only read back after writes; Blockers only come from
// list_ready. Assignee is nil from a program that does not say who a ticket
// is assigned to, and "" when nobody is.
type wireTicket struct {
	ID          string        `json:"id"`
	Key         string        `json:"key"`
	Title       string        `json:"title"`
	URL         string        `json:"url"`
	Description string        `json:"description"`
	Priority    int           `json:"priority"`
	Status      string        `json:"status"`
	Project     string        `json:"project"`
	Labels      []string      `json:"labels"`
	Comments    []string      `json:"comments"`
	Blocks      []string      `json:"blocks"`
	Related     []string      `json:"related"`
	Blockers    []wireBlocker `json:"blockers"`
	Parent      string        `json:"parent"`
	Assignee    *string       `json:"assignee"`
}

type wireBlocker struct {
	Key    string `json:"key"`
	Done   bool   `json:"done"`
	Status string `json:"status"`
}

func (w wireTicket) ticket() tracker.Ticket {
	t := tracker.Ticket{
		ID: w.ID, Key: w.Key, Title: w.Title, URL: w.URL, Description: w.Description,
		Priority: w.Priority, Status: w.Status, Project: w.Project, Labels: w.Labels, Parent: w.Parent,
	}
	if w.Assignee != nil {
		t.Assignee, t.Unassigned = *w.Assignee, *w.Assignee == ""
	}
	return t
}

var errNoTickets = errors.New(`reply has no "tickets" list`)

// ListReady asks the program for the tickets q matches, in its own order,
// and sorts them with afm's rules: no criteria is held, an unfinished
// blocker is blocked, the rest are ready. A keyed query sends the keys,
// comma-separated, and leaves out any picked ticket the program does not
// return or that is not in q.State.
func (t *Tracker) ListReady(ctx context.Context, q tracker.Query) (tracker.ReadySet, error) {
	args := map[string]string{"team": q.Team, "project": q.Project, "state": q.State}
	if q.Keyed() {
		args["keys"] = strings.Join(q.Keys, ",")
	}
	var reply struct {
		Tickets *[]wireTicket `json:"tickets"`
	}
	if err := t.call(ctx, "list_ready", args, &reply); err != nil {
		return tracker.ReadySet{}, fmt.Errorf("list %s tickets: %w", q.State, err)
	}
	if reply.Tickets == nil {
		return tracker.ReadySet{}, fmt.Errorf("list %s tickets: %w", q.State, errNoTickets)
	}
	cands := make([]tracker.Candidate, 0, len(*reply.Tickets))
	for _, w := range *reply.Tickets {
		if w.Key == "" {
			return tracker.ReadySet{}, fmt.Errorf("list %s tickets: a ticket has no key", q.State)
		}
		c := tracker.Candidate{Ticket: w.ticket()}
		for _, b := range w.Blockers {
			c.Blockers = append(c.Blockers, tracker.Blocker{Key: b.Key, Done: b.Done, Closed: slices.Contains(t.cfg.Closed, b.Status)})
		}
		cands = append(cands, c)
	}
	if q.Keyed() {
		return tracker.ClassifyKeys(q.Keys, q.State, cands), nil
	}
	return tracker.Classify(cands), nil
}

// Get fetches one ticket.
func (t *Tracker) Get(ctx context.Context, key string) (tracker.Ticket, error) {
	w, err := t.get(ctx, key)
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("get %s: %w", key, err)
	}
	return w.ticket(), nil
}

// get fetches one ticket as the program sends it, comments and links too.
func (t *Tracker) get(ctx context.Context, key string) (wireTicket, error) {
	var reply struct {
		Ticket *wireTicket `json:"ticket"`
	}
	if err := t.call(ctx, "get", map[string]string{"key": key}, &reply); err != nil {
		return wireTicket{}, err
	}
	if reply.Ticket == nil {
		return wireTicket{}, errors.New(`command tracker get: reply has no "ticket"`)
	}
	if reply.Ticket.Key != key {
		return wireTicket{}, fmt.Errorf("command tracker get: asked for %s, got %q", key, reply.Ticket.Key)
	}
	return *reply.Ticket, nil
}

// Comments reads a ticket's comments, oldest first, from the program's get
// reply. The program sends bodies only, so no comment has an author.
func (t *Tracker) Comments(ctx context.Context, key string) ([]tracker.Comment, error) {
	w, err := t.get(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("comments on %s: %w", key, err)
	}
	out := make([]tracker.Comment, 0, len(w.Comments))
	for _, body := range w.Comments {
		out = append(out, tracker.Comment{Body: body})
	}
	return out, nil
}
