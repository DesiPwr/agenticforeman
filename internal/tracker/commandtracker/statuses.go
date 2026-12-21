package commandtracker

import (
	"context"
	"errors"
	"fmt"
)

// Statuses asks the program for the status names of team's tickets.
func (t *Tracker) Statuses(ctx context.Context, team string) ([]string, error) {
	var reply struct {
		Statuses *[]string `json:"statuses"`
	}
	if err := t.call(ctx, "statuses", map[string]string{"team": team}, &reply); err != nil {
		return nil, fmt.Errorf("list team %s statuses: %w", team, err)
	}
	if reply.Statuses == nil {
		return nil, fmt.Errorf("list team %s statuses: %w", team, errors.New(`reply has no "statuses" list`))
	}
	return *reply.Statuses, nil
}
