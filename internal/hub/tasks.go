package hub

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

type taskOut struct {
	ID     int64  `json:"id"`
	Ticket string `json:"ticket,omitempty"`
	Title  string `json:"title"`
	Owner  string `json:"owner"`
	State  string `json:"state"`
}

func toTaskOut(t store.Task) taskOut {
	return taskOut{ID: t.ID, Ticket: t.TicketKey, Title: t.Title, Owner: t.Owner, State: t.State}
}

type taskCreateArgs struct {
	Title  string `json:"title"`
	Ticket string `json:"ticket"`
	Owner  string `json:"owner"`
	State  string `json:"state"`
}

func taskCreate(ctx context.Context, s *Server, a taskCreateArgs) (any, error) {
	if err := need("title", a.Title); err != nil {
		return nil, err
	}
	t, err := s.st.CreateTask(ctx, store.Task{
		RunID:     s.id.RunID,
		TicketKey: cmp.Or(a.Ticket, s.id.Ticket),
		Title:     a.Title,
		Owner:     cmp.Or(a.Owner, s.id.Agent),
		State:     cmp.Or(a.State, "open"),
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // dispatch adds the tool name
	}
	return toTaskOut(t), nil
}

type taskUpdateArgs struct {
	ID    int64  `json:"id"`
	State string `json:"state"`
	Owner string `json:"owner"`
}

// taskUpdate keeps the task's owner unless a new one is given.
func taskUpdate(ctx context.Context, s *Server, a taskUpdateArgs) (any, error) {
	if err := needID("id", a.ID); err != nil {
		return nil, err
	}
	if err := need("state", a.State); err != nil {
		return nil, err
	}
	tasks, err := s.st.ListTasks(ctx, s.id.RunID)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	i := slices.IndexFunc(tasks, func(t store.Task) bool { return t.ID == a.ID })
	if i < 0 {
		return nil, fmt.Errorf("task %d: %w", a.ID, store.ErrNotFound)
	}
	t := tasks[i]
	t.State, t.Owner = a.State, cmp.Or(a.Owner, t.Owner)
	if err := s.st.UpdateTask(ctx, s.id.RunID, t.ID, t.State, t.Owner); err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return toTaskOut(t), nil
}

func taskList(ctx context.Context, s *Server, _ struct{}) (any, error) {
	tasks, err := s.st.ListTasks(ctx, s.id.RunID)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	out := make([]taskOut, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, toTaskOut(t))
	}
	return out, nil
}
