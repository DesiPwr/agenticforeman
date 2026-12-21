package commandtracker

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// wireActivity is one history entry as the program sends it: a move to
// moved, or a comment when moved is empty.
type wireActivity struct {
	Moved  string `json:"moved"`
	Author string `json:"author"`
	Body   string `json:"body"`
}

// History asks the program for the ticket's status moves and comments,
// oldest first. A program without history replies bad_request, which wraps
// tracker.ErrUnsupported.
func (t *Tracker) History(ctx context.Context, key string) ([]tracker.Activity, error) {
	var reply struct {
		History *[]wireActivity `json:"history"`
	}
	err := t.call(ctx, "history", map[string]string{"key": key}, &reply)
	if errors.Is(err, errBadRequest) {
		return nil, fmt.Errorf("history of %s: %w: %w", key, tracker.ErrUnsupported, err)
	}
	if err != nil {
		return nil, fmt.Errorf("history of %s: %w", key, err)
	}
	if reply.History == nil {
		return nil, fmt.Errorf(`history of %s: reply has no "history" list`, key)
	}
	out := make([]tracker.Activity, 0, len(*reply.History))
	for _, w := range *reply.History {
		if w.Moved != "" {
			out = append(out, tracker.Activity{Moved: w.Moved})
			continue
		}
		out = append(out, tracker.Activity{Comment: tracker.Comment{Author: w.Author, Body: w.Body}})
	}
	return out, nil
}
