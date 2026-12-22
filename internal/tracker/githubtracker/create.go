package githubtracker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Create makes an issue, then reads it back and fails unless its title,
// status, milestone, parent, priority and labels are as asked and its
// criteria are still findable. Its status is its label, or, for done or a
// closed status, a move once it is made. Its parent is set by GitHub's
// sub-issues once it exists. An issue made but not as asked is returned,
// at least by its key, with an error wrapping tracker.ErrReadBack.
func (t *Tracker) Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	got, err := t.create(ctx, nt)
	if err != nil {
		return got, fmt.Errorf("create %q: %w", nt.Title, err)
	}
	return got, nil
}

func (t *Tracker) create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	in, parent, err := t.createInput(ctx, nt)
	if err != nil {
		return tracker.Ticket{}, err
	}
	var made issue
	if err := t.api.Call(ctx, http.MethodPost, t.path("issues"), in, &made); err != nil {
		return tracker.Ticket{}, err
	}
	if made.Number == 0 {
		return tracker.Ticket{}, errors.New("GitHub answered with no issue number")
	}
	key := t.Key(made.Number)
	// From here the issue exists, so every failure keeps its key and wraps
	// ErrReadBack: filing it again would make a second one.
	kept := tracker.Ticket{Key: key, ID: fmt.Sprint(made.ID)}
	if parent != 0 {
		if err := t.api.Call(ctx, http.MethodPost, t.path("issues/%d/sub_issues", parent), map[string]int64{"sub_issue_id": made.ID}, nil); err != nil {
			return kept, fmt.Errorf("made %s, but not under %s: %w: %w", key, nt.Parent, tracker.ErrReadBack, err)
		}
	}
	if _, closes := t.closes(nt.Status); closes {
		if err := t.moveTo(ctx, key, nt.Status); err != nil {
			return kept, fmt.Errorf("made %s, but not in %s: %w: %w", key, nt.Status, tracker.ErrReadBack, err)
		}
	}
	back, err := t.getIssue(ctx, made.Number)
	if err != nil {
		return kept, fmt.Errorf("made %s: read back: %w: %w", key, tracker.ErrReadBack, err)
	}
	got := t.toTicket(back)
	if err := sameAsAsked(got, nt); err != nil {
		return got, fmt.Errorf("made %s: %w", key, err)
	}
	return got, nil
}

// createInput is the issue to post for nt, and the number of its parent, 0
// for none. The parent is read first, so a ticket under one that is not
// there is never made.
func (t *Tracker) createInput(ctx context.Context, nt tracker.NewTicket) (map[string]any, int, error) {
	if err := t.checkTeam(nt.Team); err != nil {
		return nil, 0, err
	}
	if !oneLine(nt.Title) {
		return nil, 0, errors.New("title must be one non-blank line")
	}
	labels, err := t.labelsFor(nt)
	if err != nil {
		return nil, 0, err
	}
	if err := t.ensureLabels(ctx, labels); err != nil {
		return nil, 0, err
	}
	in := map[string]any{"title": nt.Title, "body": nt.Description, "labels": labels}
	if nt.Project != "" {
		m, err := t.ensureMilestone(ctx, nt.Project)
		if err != nil {
			return nil, 0, err
		}
		in["milestone"] = m
	}
	parent := 0
	if nt.Parent != "" {
		p, err := t.getKey(ctx, nt.Parent)
		if err != nil {
			return nil, 0, fmt.Errorf("parent: %w", err)
		}
		parent = p.Number
	}
	return in, parent, nil
}

// labelsFor is nt's labels with its status's and priority's.
func (t *Tracker) labelsFor(nt tracker.NewTicket) ([]string, error) {
	labels := slices.Clone(nt.Labels)
	if _, closes := t.closes(nt.Status); nt.Status != "" && !closes {
		if !oneLine(nt.Status) {
			return nil, fmt.Errorf("status %q must be one non-blank line", nt.Status)
		}
		labels = append(labels, StatusLabel(nt.Status))
	}
	if l := PriorityLabel(nt.Priority); l != "" {
		labels = append(labels, l)
	}
	return labels, nil
}

func sameAsAsked(got tracker.Ticket, nt tracker.NewTicket) error {
	var diff string
	switch {
	case got.Title != nt.Title:
		diff = fmt.Sprintf("title %q", got.Title)
	case nt.Status != "" && got.Status != nt.Status:
		diff = fmt.Sprintf("status %q", got.Status)
	case nt.Project != "" && got.Project != nt.Project:
		diff = fmt.Sprintf("milestone %q", got.Project)
	case nt.Parent != "" && got.Parent != nt.Parent:
		diff = fmt.Sprintf("parent %q", got.Parent)
	case got.Priority != nt.Priority && PriorityLabel(nt.Priority) != "":
		diff = fmt.Sprintf("priority %d", got.Priority)
	case tracker.HasCriteria(got.Description) != tracker.HasCriteria(nt.Description):
		diff = fmt.Sprintf("criteria findable: %v", tracker.HasCriteria(got.Description))
	}
	for _, l := range nt.Labels {
		if diff == "" && !slices.Contains(got.Labels, l) {
			diff = fmt.Sprintf("labels %v", got.Labels)
		}
	}
	if diff != "" {
		return fmt.Errorf("reads back with %s: %w", diff, tracker.ErrReadBack)
	}
	return nil
}

// FileQuestion creates q's question ticket under q.Parent, links it to
// q.Blocks, and assigns it so its owner is told: to the parent's assignee,
// else the parent's author, else the operator gh runs as. Assigning comes
// last, on an issue already made, so an owner GitHub will not assign never
// fails the filing: the ticket is returned with the error.
func (t *Tracker) FileQuestion(ctx context.Context, q tracker.Question) (tracker.Ticket, error) {
	made, err := tracker.FileQuestion(ctx, t, q)
	if made.Key == "" {
		return made, err //nolint:wrapcheck // it says which question failed
	}
	assigned, assignErr := t.assignOwner(ctx, made, q.Parent)
	if assignErr != nil {
		assignErr = fmt.Errorf("assign question %s: %w", made.Key, assignErr)
	}
	return assigned, errors.Join(err, assignErr)
}

// assignOwner assigns tk to the owner of parent and returns it as read
// back; tk as it was when assigning fails.
func (t *Tracker) assignOwner(ctx context.Context, tk tracker.Ticket, parent string) (tracker.Ticket, error) {
	owner, err := t.ownerOf(ctx, parent)
	if err != nil {
		return tk, err
	}
	return t.assign(ctx, tk, owner)
}

// assign assigns tk to owner and returns it as read back; tk as it was when
// assigning fails.
func (t *Tracker) assign(ctx context.Context, tk tracker.Ticket, owner string) (tracker.Ticket, error) {
	n, err := t.Number(tk.Key)
	if err != nil {
		return tk, err
	}
	if err := t.api.Call(ctx, http.MethodPatch, t.path("issues/%d", n), map[string][]string{"assignees": {owner}}, nil); err != nil {
		return tk, err
	}
	back, err := t.getIssue(ctx, n)
	if err != nil {
		return tk, fmt.Errorf("read back: %w", err)
	}
	got := t.toTicket(back)
	if !slices.ContainsFunc(back.Assignees, func(l login) bool { return l.Login == owner }) {
		return got, fmt.Errorf("reads back assigned to %q, want %q: %w", got.Assignee, owner, tracker.ErrReadBack)
	}
	return got, nil
}

// ownerOf is who answers a question filed under parent: its assignee, else
// its author when a person wrote it, else the operator.
func (t *Tracker) ownerOf(ctx context.Context, parent string) (string, error) {
	if parent != "" {
		p, err := t.getKey(ctx, parent)
		if err != nil {
			return "", fmt.Errorf("find the owner of %s: %w", parent, err)
		}
		if len(p.Assignees) > 0 {
			return p.Assignees[0].Login, nil
		}
		if p.User != nil && p.User.Type == "User" && p.User.Login != "" {
			return p.User.Login, nil
		}
	}
	return t.operatorLogin(ctx)
}

// operatorLogin is the login gh runs as, read once.
func (t *Tracker) operatorLogin(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.operator != "" {
		return t.operator, nil
	}
	var me login
	if err := t.api.Call(ctx, http.MethodGet, "user", nil, &me); err != nil {
		return "", fmt.Errorf("read who gh runs as: %w", err)
	}
	if me.Login == "" {
		return "", errors.New("read who gh runs as: GitHub named no login")
	}
	t.operator = me.Login
	return me.Login, nil
}
