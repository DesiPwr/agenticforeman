package githubtracker

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// FindQuestion is the oldest open issue labelled a question, in q.Project's
// milestone when set, whose body has marker's line. It lists the label
// rather than searching, as GitHub's search index lags a new issue.
func (t *Tracker) FindQuestion(ctx context.Context, q tracker.Query, marker string) (tracker.Ticket, error) {
	if err := t.checkTeam(q.Team); err != nil {
		return tracker.Ticket{}, fmt.Errorf("find question %s: %w", marker, err)
	}
	v := url.Values{"state": {"open"}, "labels": {tracker.LabelQuestion}, "sort": {"created"}, "direction": {"asc"}}
	if q.Project != "" {
		m, ok, err := t.milestone(ctx, q.Project)
		if err != nil {
			return tracker.Ticket{}, fmt.Errorf("find question %s: %w", marker, err)
		}
		if !ok {
			return tracker.Ticket{}, fmt.Errorf("find question %s: no milestone %q: %w", marker, q.Project, tracker.ErrNotFound)
		}
		v.Set("milestone", strconv.Itoa(m))
	}
	all, err := listAll[issue](ctx, t.api, t.path("issues?%s", v.Encode()))
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("find question %s: %w", marker, err)
	}
	line := tracker.MarkerLine(marker)
	for _, is := range all {
		if is.PullRequest == nil && slices.Contains(strings.Split(is.body(), "\n"), line) {
			return t.toTicket(is), nil
		}
	}
	return tracker.Ticket{}, fmt.Errorf("find question %s: %w", marker, tracker.ErrNotFound)
}
