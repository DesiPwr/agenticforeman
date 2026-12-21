package store

import (
	"context"
	"fmt"
	"time"
)

// Task is one item on a run's shared task board. TicketKey is empty for a
// task not tied to a ticket.
type Task struct {
	ID        int64
	RunID     int64
	TicketKey string
	Title     string
	Owner     string
	State     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// CreateTask stores a task and returns it with its ID and times filled in.
// The run must exist.
func (s *Store) CreateTask(ctx context.Context, t Task) (Task, error) {
	now := s.now().UTC()
	stamp := now.Format(timeLayout)
	id, err := insertID(ctx, s.db, fmt.Sprintf("create task in run %d", t.RunID),
		`INSERT INTO tasks (run_id, ticket_key, title, owner, state, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		t.RunID, t.TicketKey, t.Title, t.Owner, t.State, stamp, stamp)
	if err != nil {
		return Task{}, err
	}
	t.ID, t.CreatedAt, t.UpdatedAt = id, now, now
	return t, nil
}

// UpdateTask sets one of a run's tasks' state and owner, or returns an error
// wrapping ErrNotFound when the run has no such task.
func (s *Store) UpdateTask(ctx context.Context, runID, id int64, state, owner string) error {
	return execOne(ctx, s.db, fmt.Sprintf("update task %d in run %d", id, runID),
		`UPDATE tasks SET state = ?, owner = ?, updated_at = ? WHERE run_id = ? AND id = ?`,
		state, owner, s.stamp(), runID, id)
}

// ListTasks returns a run's tasks in the order they were created.
func (s *Store) ListTasks(ctx context.Context, runID int64) ([]Task, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list tasks in run %d", runID), scanTask,
		`SELECT id, run_id, ticket_key, title, owner, state, created_at, updated_at
		 FROM tasks WHERE run_id = ? ORDER BY id`, runID)
}

func scanTask(sc scanner) (Task, error) {
	var t Task
	var created, updated string
	if err := sc.Scan(&t.ID, &t.RunID, &t.TicketKey, &t.Title, &t.Owner, &t.State, &created, &updated); err != nil {
		return Task{}, err //nolint:wrapcheck // queryAll wraps
	}
	var err error
	if t.CreatedAt, err = parseTime(created); err != nil {
		return Task{}, err
	}
	if t.UpdatedAt, err = parseTime(updated); err != nil {
		return Task{}, err
	}
	return t, nil
}
