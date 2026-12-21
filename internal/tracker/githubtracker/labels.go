package githubtracker

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// labelColor is the colour of a label afm makes: grey, as it only names a
// status or priority, purple for a question.
func labelColor(name string) string {
	if name == tracker.LabelQuestion {
		return "d876e3"
	}
	return "ededed"
}

// ensureLabels makes each of names the repository lacks, so a fresh
// repository works, and reads the labels back. The names known are kept,
// so a label is looked for once.
func (t *Tracker) ensureLabels(ctx context.Context, names []string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.allKnown(names) {
		return nil
	}
	if err := t.readLabels(ctx); err != nil {
		return err
	}
	var made []string
	for _, n := range names {
		if t.labels[n] {
			continue
		}
		in := map[string]string{"name": n, "color": labelColor(n), "description": "Kept by afm"}
		if err := t.api.Call(ctx, http.MethodPost, t.path("labels"), in, nil); err != nil {
			return fmt.Errorf("make label %q: %w", n, err)
		}
		made = append(made, n)
	}
	if len(made) == 0 {
		return nil
	}
	if err := t.readLabels(ctx); err != nil {
		return fmt.Errorf("read back labels: %w", err)
	}
	for _, n := range made {
		if !t.labels[n] {
			return fmt.Errorf("label %q reads back missing: %w", n, tracker.ErrReadBack)
		}
	}
	return nil
}

func (t *Tracker) allKnown(names []string) bool {
	for _, n := range names {
		if !t.labels[n] {
			return false
		}
	}
	return true
}

// readLabels reads every label the repository has. Its caller holds t.mu.
func (t *Tracker) readLabels(ctx context.Context) error {
	all, err := listAll[struct {
		Name string `json:"name"`
	}](ctx, t.api, t.path("labels"))
	if err != nil {
		return fmt.Errorf("list labels of %s: %w", t.cfg.Repo, err)
	}
	t.labels = make(map[string]bool, len(all))
	for _, l := range all {
		t.labels[l.Name] = true
	}
	return nil
}

type milestone struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
}

// milestone is the number of the milestone titled title, open or closed,
// false when the repository has none.
func (t *Tracker) milestone(ctx context.Context, title string) (int, bool, error) {
	all, err := listAll[milestone](ctx, t.api, t.path("milestones?state=all"))
	if err != nil {
		return 0, false, fmt.Errorf("list milestones of %s: %w", t.cfg.Repo, err)
	}
	for _, m := range all {
		if strings.EqualFold(strings.TrimSpace(m.Title), strings.TrimSpace(title)) {
			return m.Number, true, nil
		}
	}
	return 0, false, nil
}

// ensureMilestone is the number of the milestone titled title, made when
// the repository has none, as a project is to the other trackers.
func (t *Tracker) ensureMilestone(ctx context.Context, title string) (int, error) {
	n, ok, err := t.milestone(ctx, title)
	if err != nil || ok {
		return n, err
	}
	if err := t.api.Call(ctx, http.MethodPost, t.path("milestones"), map[string]string{"title": title}, nil); err != nil {
		return 0, fmt.Errorf("make milestone %q: %w", title, err)
	}
	n, ok, err = t.milestone(ctx, title)
	if err != nil {
		return 0, fmt.Errorf("read back milestone %q: %w", title, err)
	}
	if !ok {
		return 0, fmt.Errorf("milestone %q reads back missing: %w", title, tracker.ErrReadBack)
	}
	return n, nil
}
